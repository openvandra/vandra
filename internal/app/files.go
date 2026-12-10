package app

import (
	"bufio"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/hidden"
	"github.com/Bowl42/vandra/internal/apppb"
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
		return nil, err
	}
	limit := q.GetLimit()
	if limit == 0 || limit > maxFound {
		limit = maxFound
	}
	rank := newFileRank(q.GetText(), int(limit))
	partial, err := gitFiles(ctx, dir, filesLimits, rank.add)
	if err != nil && ctx.Err() == nil {
		rank = newFileRank(q.GetText(), int(limit))
		partial, err = walkFiles(ctx, dir, filesLimits, rank.add)
	}
	if err != nil {
		return nil, err
	}
	return proto.Marshal(&apppb.FoundFiles{Files: rank.files(), Partial: partial})
}

// gitFiles lists what git tracks or would track in dir, relative to dir.
// It fails when dir is not in a work tree or git is missing.
func gitFiles(ctx context.Context, dir string, limits fileLimits, add func(string)) (bool, error) {
	// Listing must not start a repository's fsmonitor or take its index lock.
	cmd := hidden.CommandContext(ctx, "git", "-C", dir, "-c", "core.fsmonitor=false",
		"ls-files", "-co", "--exclude-standard", "-z")
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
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

// walkFiles lists the files under dir without git, skipping dependency and
// build directories and never following a symlinked directory.
func walkFiles(ctx context.Context, dir string, limits fileLimits, add func(string)) (bool, error) {
	partial, visited := false, 0
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if path == dir {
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
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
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
			if st, err := os.Stat(path); err != nil || st.IsDir() {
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
