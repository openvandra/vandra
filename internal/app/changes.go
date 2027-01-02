package app

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/safegit"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	changesQuery = "git.changes"
	// maxChangedFiles bounds the files a listing of changes names.
	maxChangedFiles = 1000
	// tokenChangesReserve leaves room for ForwardedAnswer when a token query
	// is forwarded between Nodes under keywire's MaxQueryResult ceiling.
	tokenChangesReserve = 128
	// emptyTree is git's tree of nothing, what a repository without a
	// commit is compared with.
	emptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
)

// probeGitRepository is gitRepository; tests wrap it to inject probe errors.
var probeGitRepository = gitRepository

type changeLister struct{ a *App }

func (c changeLister) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if peer.Role == keywire.RoleGuest {
		return (manageQuery{c.a, changesQuery}).Query(ctx, peer, args)
	}
	if t, ok := tokenFrom(ctx, peer); ok {
		return c.queryToken(ctx, t, args)
	}
	return c.queryMember(ctx, args)
}

func (c changeLister) queryToken(ctx context.Context, t *apppb.Token, args []byte) ([]byte, error) {
	budget := state.DefaultLimits().MaxQueryResult - tokenChangesReserve
	scope := t.GetScope()
	switch scope.GetKind().(type) {
	case *apppb.TokenScope_Network, *apppb.TokenScope_Node:
		out, err := c.memberChanges(ctx, args)
		if err != nil {
			return nil, err
		}
		fitTokenChanges(out, budget)
		return proto.Marshal(out)
	}
	var q apppb.ListChanges
	if err := proto.Unmarshal(args, &q); err != nil {
		return nil, invalid("malformed changes query")
	}
	if !validID(q.GetSessionId()) {
		return nil, invalid("malformed session id")
	}
	changeScope := q.GetScope()
	if changeScope != apppb.ChangeScope_CHANGE_SCOPE_UNCOMMITTED && changeScope != apppb.ChangeScope_CHANGE_SCOPE_BRANCH {
		return nil, invalid("unknown scope")
	}
	if p := q.GetPath(); p != "" && (filepath.IsAbs(p) || !filepath.IsLocal(p) || len(p) > 4096) {
		return nil, invalid("path must be relative to the repository and within it")
	}
	s, _, ok, err := c.a.lookup(ctx, q.GetSessionId())
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, &state.Rejection{Code: "not_found", Message: "no such session"}
	}
	st, err := os.Stat(s.Cwd)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return proto.Marshal(&apppb.Changes{})
		}
		return nil, err
	}
	if !st.IsDir() {
		return proto.Marshal(&apppb.Changes{})
	}
	isRepo, err := probeGitRepository(ctx, s.Cwd)
	if err != nil {
		return nil, err
	}
	if !isRepo {
		return proto.Marshal(&apppb.Changes{})
	}
	top, err := gitLine(ctx, s.Cwd, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, err
	}
	realTop := resolvedPath(top)
	if c.a.repoRootAuthorized(ctx, scope, realTop, true) {
		out, err := c.changes(ctx, s.Cwd, changeScope, q.GetPath())
		if err != nil {
			return nil, err
		}
		fitTokenChanges(out, budget)
		return proto.Marshal(out)
	}
	var root string
	switch k := scope.GetKind().(type) {
	case *apppb.TokenScope_Project:
		root = k.Project.GetDir()
	case *apppb.TokenScope_Session:
		root = s.Cwd
	default:
		return nil, forbidden()
	}
	if strings.HasPrefix(q.GetPath(), ":") {
		return nil, forbidden()
	}
	if err := localSharePath(q.GetPath()); err != nil {
		return nil, err
	}
	confined, err := repositoryPath(root, realTop, q.GetPath())
	if err != nil {
		return nil, err
	}
	if confined != "" && (filepath.IsAbs(confined) || !filepath.IsLocal(confined) || len(confined) > 4096) {
		return nil, invalid("path must be relative to the repository and within it")
	}
	result, err := c.changes(ctx, s.Cwd, changeScope, confined)
	if err != nil {
		return nil, err
	}
	// The repository root is outside this token's scope (e.g. a monorepo
	// subdirectory), so redact repository-wide branch/base/commit metadata.
	result.Branch = ""
	result.Base = ""
	result.Ahead = 0
	result.Behind = 0
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	for _, file := range result.GetFiles() {
		for _, p := range []string{file.GetPath(), file.GetOldPath()} {
			if p == "" {
				continue
			}
			rel, err := filepath.Rel(realRoot, filepath.Join(realTop, filepath.FromSlash(p)))
			if err != nil {
				return nil, err
			}
			if err := confinedPath(root, rel); err != nil {
				return nil, err
			}
		}
	}
	fitTokenChanges(result, budget)
	return proto.Marshal(result)
}

// trimInvalidUTF8Suffix drops any incomplete trailing UTF-8 rune bytes (at
// most three bytes) from a sliced string prefix without scanning backward past
// valid multibyte characters.
func trimInvalidUTF8Suffix(s string) string {
	if len(s) == 0 {
		return s
	}
	i := len(s)
	for i > 0 && !utf8.RuneStart(s[i-1]) {
		i--
	}
	if i == 0 {
		return ""
	}
	if utf8.FullRuneInString(s[i-1:]) {
		return s
	}
	return s[:i-1]
}

// fitTokenChanges bounds the encoded Changes message to budget bytes (leaving
// room for token forwarding) and marks Partial whenever diff text or file
// entries must be truncated.
func fitTokenChanges(out *apppb.Changes, budget int) {
	if proto.Size(out) <= budget {
		return
	}
	out.Partial = true
	if out.Diff != "" {
		saved := out.Diff
		out.Diff = ""
		base := proto.Size(out)
		avail := budget - base - 8
		if avail > 0 {
			if len(saved) > avail {
				saved = saved[:avail]
				if i := strings.LastIndex(saved, "\ndiff --git "); i >= avail/2 {
					saved = saved[:i+1]
				} else if nl := strings.LastIndexByte(saved, '\n'); nl >= avail/2 {
					saved = saved[:nl+1]
				} else {
					saved = trimInvalidUTF8Suffix(saved)
				}
			}
			out.Diff = saved
			for proto.Size(out) > budget && len(out.Diff) > 0 {
				if nl := strings.LastIndexByte(out.Diff[:len(out.Diff)-1], '\n'); nl >= len(out.Diff)/2 {
					out.Diff = out.Diff[:nl+1]
					continue
				}
				cut := max(0, len(out.Diff)-max(1, proto.Size(out)-budget))
				out.Diff = trimInvalidUTF8Suffix(out.Diff[:cut])
			}
		}
	}
	if proto.Size(out) > budget {
		out.Diff = ""
		for len(out.Files) > 0 && proto.Size(out) > budget {
			out.Files = out.Files[:len(out.Files)-1]
		}
	}
}

func (c changeLister) queryMember(ctx context.Context, args []byte) ([]byte, error) {
	out, err := c.memberChanges(ctx, args)
	if err != nil {
		return nil, err
	}
	return proto.Marshal(out)
}

func (c changeLister) memberChanges(ctx context.Context, args []byte) (*apppb.Changes, error) {
	var q apppb.ListChanges
	if err := proto.Unmarshal(args, &q); err != nil {
		return nil, invalid("malformed changes query")
	}
	if !validID(q.GetSessionId()) {
		return nil, invalid("malformed session id")
	}
	scope := q.GetScope()
	if scope != apppb.ChangeScope_CHANGE_SCOPE_UNCOMMITTED && scope != apppb.ChangeScope_CHANGE_SCOPE_BRANCH {
		return nil, invalid("unknown scope")
	}
	path := q.GetPath()
	if path != "" && (filepath.IsAbs(path) || !filepath.IsLocal(path) || len(path) > 4096) {
		return nil, invalid("path must be relative to the repository and within it")
	}
	s, _, ok, err := c.a.lookup(ctx, q.GetSessionId())
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, &state.Rejection{Code: "not_found", Message: "no such session"}
	}
	return c.changes(ctx, s.Cwd, scope, path)
}

// changes lists what dir's repository changed in scope, but for what is
// private: a home directory can be a repository, too.
func (c changeLister) changes(ctx context.Context, dir string, scope apppb.ChangeScope, path string) (*apppb.Changes, error) {
	out := &apppb.Changes{}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return out, nil
	}
	if ok, err := gitRepository(ctx, dir); err != nil || !ok {
		return out, err
	}
	out.Repository = true
	top, err := gitLine(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, err
	}
	// The repository's own configuration can place its files elsewhere.
	filter, checked, err := c.a.readableDir(ctx, filepath.Clean(filepath.FromSlash(top)))
	if err != nil {
		return nil, err
	}
	out.Branch, _ = gitLine(ctx, top, "symbolic-ref", "--quiet", "--short", "HEAD")
	head := "HEAD"
	if _, err := gitLine(ctx, top, "rev-parse", "--verify", "--quiet", "HEAD"); err != nil {
		head = emptyTree // no commit yet
	}
	from := head
	if out.Base = baseOf(ctx, top, out.Branch); out.Base != "" && head == "HEAD" {
		if counts, err := gitLine(ctx, top, "rev-list", "--left-right", "--count", out.Base+"...HEAD"); err == nil {
			behind, ahead, _ := strings.Cut(counts, "\t")
			b, _ := strconv.Atoi(behind)
			a, _ := strconv.Atoi(ahead)
			out.Behind, out.Ahead = int32(b), int32(a)
		}
		if scope == apppb.ChangeScope_CHANGE_SCOPE_BRANCH {
			if from, err = gitLine(ctx, top, "merge-base", out.Base, "HEAD"); err != nil {
				return nil, err
			}
		}
	} else if scope == apppb.ChangeScope_CHANGE_SCOPE_BRANCH {
		return out, nil // nothing to compare the branch with
	}

	r, done, err := newFilesIndex(ctx, top)
	if err != nil {
		return nil, err
	}
	defer done()
	// Never into submodules: their configuration is theirs, and git
	// passes them none of the overrides.
	diff := []string{"diff", "--no-color", "--no-ext-diff", "--no-textconv", "--ignore-submodules=all", "-M", from}
	if path != "" {
		diff = append(diff, "--", ":(literal)"+path)
	} else {
		diff = append(diff, "--", ".")
	}
	diff = append(diff, filter.pathspecs(checked.real)...)
	diff, files, partial, cut, err := readableDiff(ctx, r, diff, newFoundPaths(filter, checked.real))
	if err != nil {
		return nil, err
	}
	out.Partial = partial || cut || len(files) > maxChangedFiles
	out.Files = slices.Clone(files[:min(len(files), maxChangedFiles)])
	slices.SortFunc(out.Files, func(x, y *apppb.ChangedFile) int { return strings.Compare(x.GetPath(), y.GetPath()) })
	if cut {
		return out, c.unchanged(ctx, checked, files) // the rest of the files were not checked
	}
	text, partial, err := runGit(ctx, r, diff...)
	if err != nil {
		return nil, err
	}
	if partial {
		// Only whole files: a cut one would read as if it ended there.
		if i := bytes.LastIndex(text, []byte("\ndiff --git ")); i >= 0 {
			text = text[:i+1]
		}
		out.Partial = true
	}
	out.Diff = string(text)
	// It can tell of a file that was not named, and so not checked, before.
	again, _, err := namedFiles(ctx, r, diff)
	if err != nil {
		return nil, err
	}
	if !slices.EqualFunc(files, again, sameFile) {
		return nil, &state.Rejection{Code: "forbidden", Message: "the files changed while they were read"}
	}
	return out, c.unchanged(ctx, checked, files)
}

// unchanged refuses changes when, once they were read, the directory is no
// longer the one checked, or one of the files is private.
func (c changeLister) unchanged(ctx context.Context, checked readablePath, files []*apppb.ChangedFile) error {
	filter, now, err := c.a.readableDir(ctx, checked.path)
	if err != nil || !checked.same(now) {
		return pathForbidden()
	}
	found := newFoundPaths(filter, checked.real)
	for _, f := range files {
		for _, path := range []string{f.GetPath(), f.GetOldPath()} {
			if path != "" && !found.readable(ctx, path) {
				return pathForbidden()
			}
		}
	}
	return ctx.Err()
}

const (
	// maxLeftOut bounds the files a diff is told by name to leave out.
	maxLeftOut = 256
	// maxDiffTries bounds how often one is made again for more of them.
	maxDiffTries = 3
)

// readableDiff is diff, a git diff that ends in its pathspecs, leaving out
// the files it names that found does not have readable, with the files that
// are left: partial, if any were left out; cut, if git named more than was
// read. The rules' own paths are left out already: these are other names of
// private files.
func readableDiff(ctx context.Context, r *safegit.Repo, diff []string, found *foundPaths) (_ []string, _ []*apppb.ChangedFile, partial, cut bool, _ error) {
	left := 0
	for range maxDiffTries {
		files, cut, err := namedFiles(ctx, r, diff)
		if err != nil {
			return nil, nil, false, false, err
		}
		was := left
		for _, f := range files {
			for _, path := range []string{f.GetPath(), f.GetOldPath()} {
				if path != "" && !found.readable(ctx, path) {
					diff = append(diff, ":(top,exclude,literal)"+path)
					left++
				}
			}
			if left > maxLeftOut {
				return nil, nil, false, false, pathForbidden()
			}
		}
		if left == was {
			return diff, files, left > 0, cut, nil
		}
	}
	return nil, nil, false, false, pathForbidden()
}

// namedFiles are the files diff tells of, and whether git named more than
// was read.
func namedFiles(ctx context.Context, r *safegit.Repo, diff []string) ([]*apppb.ChangedFile, bool, error) {
	numstat, cut, err := runGit(ctx, r, slices.Insert(slices.Clone(diff), 1, "--numstat", "-z")...)
	if err != nil {
		return nil, false, err
	}
	files, short := parseNumstat(numstat)
	return files, cut || short, nil
}

// sameFile says whether both name one file, whatever is in it by now.
func sameFile(x, y *apppb.ChangedFile) bool {
	return x.GetPath() == y.GetPath() && x.GetOldPath() == y.GetOldPath()
}

// newFilesIndex returns git for top using a copy of its index in which
// every new file is meant to be added, so that a diff shows new files as
// well, without the repository's own index changing.
func newFilesIndex(ctx context.Context, top string) (*safegit.Repo, func(), error) {
	r, err := safegit.Open(ctx, top)
	if err != nil {
		return nil, nil, err
	}
	tmp, err := os.CreateTemp("", "vandra-index-")
	if err != nil {
		return nil, nil, err
	}
	done := func() { _ = os.Remove(tmp.Name()) }
	index, err := gitLine(ctx, top, "rev-parse", "--git-path", "index")
	if err == nil {
		if !filepath.IsAbs(index) {
			index = filepath.Join(top, index)
		}
		// Not a pipe or device the repository put there: one would hold this.
		src, info, err := openRegular(index)
		if err == nil {
			_, err = io.Copy(tmp, io.LimitReader(src, 1<<30))
			_ = src.Close()
			// Git rechecks same-size edits at or after the index timestamp.
			if err == nil {
				err = os.Chtimes(tmp.Name(), info.ModTime(), info.ModTime())
			}
		} else if errors.Is(err, os.ErrNotExist) {
			err = nil
		}
		if err != nil {
			_ = tmp.Close()
			done()
			return nil, nil, err
		}
	}
	if err := tmp.Close(); err != nil {
		done()
		return nil, nil, err
	}
	r = r.WithIndex(tmp.Name())
	// Adding looks into submodules, which run their own configuration:
	// leave them out.
	links, err := gitlinks(ctx, r)
	if err != nil {
		done()
		return nil, nil, err
	}
	if err := addIntents(ctx, r, links); err != nil {
		done()
		return nil, nil, err
	}
	return r, done, nil
}

// addIntents adds every file but the submodules at links to r's index as
// intended, the pathspecs on standard input, which, unlike arguments,
// has no length limit.
func addIntents(ctx context.Context, r *safegit.Repo, links []string) error {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	var specs bytes.Buffer
	specs.WriteString(".\x00")
	for _, path := range links {
		specs.WriteString(":(exclude,literal)" + path + "\x00")
	}
	cmd := r.Command(ctx, "add", "--intent-to-add", "--all", "--pathspec-from-file=-", "--pathspec-file-nul")
	cmd.Stdin = &specs
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git add: %w", err)
	}
	return nil
}

const (
	// maxGitlinks bounds the submodules a listing of changes leaves out.
	maxGitlinks = 4096
	// maxIndexListing bounds the index read to find them.
	maxIndexListing = 256 << 20
)

// gitlinks are the paths of the submodules in r's index, read as a
// stream: an index lists every file.
func gitlinks(ctx context.Context, r *safegit.Repo) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	cmd := r.Command(ctx, "ls-files", "--stage", "-z")
	cmd.WaitDelay = time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	links, err := readGitlinks(bufio.NewReaderSize(io.LimitReader(stdout, maxIndexListing+1), 64<<10))
	if err != nil {
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	if err != nil {
		return nil, err
	}
	return links, waitErr
}

func readGitlinks(r *bufio.Reader) ([]string, error) {
	var links []string
	read := 0
	for {
		entry, err := r.ReadSlice(0)
		read += len(entry)
		if read > maxIndexListing {
			return nil, errors.New("the repository's index exceeds the listing limit")
		}
		if errors.Is(err, io.EOF) && len(entry) == 0 {
			return links, nil
		}
		if err != nil {
			return nil, fmt.Errorf("reading the index listing: %w", err)
		}
		meta, path, ok := bytes.Cut(entry[:len(entry)-1], []byte{'\t'})
		if ok && bytes.HasPrefix(meta, []byte("160000 ")) {
			if len(links) == maxGitlinks {
				return nil, errors.New("the repository has too many submodules to leave out")
			}
			links = append(links, string(path))
		}
	}
}

// baseOf is what branch is compared with: the remote's default branch,
// or failing that a local main or master; for that branch itself, its
// upstream.
func baseOf(ctx context.Context, top, branch string) string {
	base, err := gitLine(ctx, top, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD")
	if err != nil {
		base = ""
		for _, b := range []string{"main", "master"} {
			if _, err := gitLine(ctx, top, "rev-parse", "--verify", "--quiet", "refs/heads/"+b); err == nil {
				base = b
				break
			}
		}
	}
	if base == "" || branch == "" || strings.TrimPrefix(base, "origin/") != branch {
		return base
	}
	up, err := gitLine(ctx, top, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{upstream}")
	if err != nil {
		return ""
	}
	return up
}

// gitLine runs git and returns its output's first line.
func gitLine(ctx context.Context, dir string, args ...string) (string, error) {
	b, _, err := worktreeGit(ctx, dir, args...)
	if err != nil {
		return "", err
	}
	line, _, _ := strings.Cut(string(b), "\n")
	if line == "" {
		return "", errors.New("git printed nothing")
	}
	return line, nil
}

// parseNumstat reads `git diff --numstat -z`, reporting whether it was cut
// short. A name that is cut is none of the files.
func parseNumstat(b []byte) ([]*apppb.ChangedFile, bool) {
	var files []*apppb.ChangedFile
	whole := b[:bytes.LastIndexByte(b, 0)+1]
	fields := strings.Split(string(whole), "\x00")
	for i := 0; i < len(fields); i++ {
		if fields[i] == "" {
			continue
		}
		parts := strings.SplitN(fields[i], "\t", 3)
		if len(parts) != 3 {
			return files, true
		}
		f := &apppb.ChangedFile{Path: parts[2]}
		if parts[2] == "" { // a rename: its old and new paths follow
			if i+2 >= len(fields) || fields[i+2] == "" {
				return files, true
			}
			f.OldPath, f.Path = fields[i+1], fields[i+2]
			i += 2
		}
		if parts[0] == "-" {
			f.Binary = true
		} else {
			added, _ := strconv.Atoi(parts[0])
			removed, _ := strconv.Atoi(parts[1])
			f.Added, f.Removed = int32(added), int32(removed)
		}
		files = append(files, f)
	}
	return files, len(whole) != len(b)
}
