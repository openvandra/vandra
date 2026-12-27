package app

import (
	"bufio"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/safegit"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	filesQuery = "file.find"
	// maxFilesText bounds what is looked for.
	maxFilesText = 256
	maxFound     = 50
	maxFilePath  = 4 << 10
)

// fileLimits bound one listing: bytes read from git, paths taken, and how
// many directories deep a walk goes.
type fileLimits struct {
	bytes, paths, depth int
}

var filesLimits = fileLimits{bytes: 8 << 20, paths: 50_000, depth: 12}

// filer answers the "files" query.
type filer struct{ a *App }

func (f filer) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if peer.Role == keywire.RoleGuest {
		return (manageQuery{f.a, filesQuery}).Query(ctx, peer, args)
	}
	return f.queryMember(ctx, args)
}

func (f filer) queryMember(ctx context.Context, args []byte) ([]byte, error) {
	var q apppb.FindFiles
	if err := proto.Unmarshal(args, &q); err != nil {
		return nil, invalid("malformed files query")
	}
	if len(q.GetText()) > maxFilesText || !utf8.ValidString(q.GetText()) {
		return nil, invalid("files text must be at most 256 bytes of UTF-8")
	}
	dir := q.GetCwd()
	if id := q.GetSessionId(); id != "" {
		s, _, ok, err := f.a.lookup(ctx, id)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, &state.Rejection{Code: "not_found", Message: "no session " + id}
		}
		dir = s.Cwd
	}
	if err := validDir(dir); err != nil {
		if cleanAbs(dir) && newPathFilter(ctx, f.a).hides(dir) {
			return nil, pathForbidden()
		}
		return nil, err
	}
	filter, checked, err := f.a.readableDir(ctx, dir)
	if err != nil {
		return nil, err
	}
	d, err := checked.openDir(ctx, filter)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	found := newFoundPaths(d.filter, checked.real)
	found.root = d.root
	limit := q.GetLimit()
	if limit == 0 || limit > maxFound {
		limit = maxFound
	}
	rank := newFileRank(q.GetText(), int(limit))
	rank.keep = found.listed
	partial, err := gitFiles(ctx, checked.real, filesLimits, rank.add)
	if err != nil && ctx.Err() == nil {
		rank = newFileRank(q.GetText(), int(limit))
		rank.keep = found.listed
		partial, err = walkFiles(ctx, d.root.FS(), checked.real, filesLimits, rank.add)
	}
	if err != nil {
		return nil, err
	}
	// The directory, a link in it or a rule can have changed meanwhile.
	filter, now, err := f.a.readableDir(ctx, checked.path)
	if err != nil || !checked.same(now) {
		return nil, pathForbidden()
	}
	found = newFoundPaths(filter, checked.real)
	found.root = d.root
	files := slices.DeleteFunc(rank.files(), func(file *apppb.FoundFile) bool { return !found.listed(file.GetPath()) })
	return proto.Marshal(&apppb.FoundFiles{Files: files, Partial: partial})
}

var errOtherWorkTree = errors.New("the repository keeps its files elsewhere")

// containsDir says whether dir is top or in it.
func containsDir(top, dir string) bool {
	want, err := os.Stat(top)
	if err != nil {
		return false
	}
	for {
		if st, err := os.Stat(dir); err != nil || os.SameFile(st, want) {
			return err == nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

// gitFiles lists what git tracks or would track in dir, relative to dir.
// It fails when dir is not in a work tree, as when the repository's own
// configuration puts that elsewhere, or git is missing.
func gitFiles(ctx context.Context, dir string, limits fileLimits, add func(string)) (bool, error) {
	r, err := safegit.Open(ctx, dir)
	if err != nil {
		return false, err
	}
	top, _, err := runGit(ctx, r, "rev-parse", "--show-toplevel")
	if err != nil {
		return false, err
	}
	if !containsDir(filepath.FromSlash(strings.TrimSuffix(string(top), "\n")), dir) {
		return false, errOtherWorkTree
	}
	cmd := r.Command(ctx, "ls-files", "-co", "--exclude-standard", "-z")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return false, err
	}
	if err := cmd.Start(); err != nil {
		return false, err
	}
	partial, err := readGitFiles(ctx, stdout, limits, add)
	if partial || err != nil {
		_ = cmd.Process.Kill()
	}
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err != nil {
		return false, err
	}
	if partial {
		return true, nil
	}
	return false, waitErr
}

func readGitFiles(ctx context.Context, src io.Reader, limits fileLimits, add func(string)) (bool, error) {
	r := bufio.NewReaderSize(io.LimitReader(src, int64(limits.bytes)), maxFilePath+1)
	seen := make(map[string]struct{})
	read, paths := 0, 0
	long := false
	for {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		part, err := r.ReadSlice(0)
		read += len(part)
		if errors.Is(err, bufio.ErrBufferFull) {
			long = true
			continue
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return read >= limits.bytes, nil
			}
			return false, err
		}
		paths++
		if !long {
			path := filepath.ToSlash(string(part[:len(part)-1]))
			if validFilePath(path) {
				if _, ok := seen[path]; !ok {
					seen[path] = struct{}{}
					add(path)
				}
			}
		}
		long = false
		if read >= limits.bytes || paths >= limits.paths {
			return true, nil
		}
	}
}

// walkFiles lists the files in tree, which is dir, without git, skipping
// dependency and build directories and never following a symlinked
// directory.
func walkFiles(ctx context.Context, tree fs.FS, dir string, limits fileLimits, add func(string)) (bool, error) {
	partial, visited := false, 0
	err := fs.WalkDir(tree, ".", func(rel string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if rel == "." {
			return err
		}
		if visited >= limits.paths {
			partial = true
			return fs.SkipAll
		}
		visited++
		if err != nil {
			return nil
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", ".hg", ".svn", "vendor", "dist", "build", ".venv", "target", "__pycache__":
				return fs.SkipDir
			}
			if strings.Count(rel, "/") >= limits.depth {
				partial = true
				return fs.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			if st, err := os.Stat(filepath.Join(dir, filepath.FromSlash(rel))); err != nil || st.IsDir() {
				return nil
			}
		}
		if validFilePath(rel) {
			add(rel)
		}
		return nil
	})
	if err == nil {
		err = ctx.Err()
	}
	return partial, err
}

// validFilePath accepts only clean, relative, "/"-separated paths.
func validFilePath(path string) bool {
	if path == "" || len(path) > maxFilePath || filepath.IsAbs(path) || !utf8.ValidString(path) {
		return false
	}
	for part := range strings.SplitSeq(path, "/") {
		if part == ".." || part == "." || part == "" {
			return false
		}
	}
	return true
}
