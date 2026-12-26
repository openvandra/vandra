package app

import (
	"cmp"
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
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	dirsQuery = "file.list"
	// dirsChunk is how many entries one read of a directory takes.
	dirsChunk = 256
)

// dirsLimits bound one listing: the directories it returns and the entries
// it looks at to find them.
type dirsLimits struct {
	dirs, entries int
}

var listLimits = dirsLimits{dirs: 500, entries: 50_000}

// dirLister answers the "dirs" query.
type dirLister struct{ a *App }

func (h dirLister) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	var q apppb.ListDirectories
	if err := proto.Unmarshal(args, &q); err != nil {
		return nil, invalid("malformed dirs query")
	}
	home := h.a.Home
	if home == "" {
		if dir, err := os.UserHomeDir(); err == nil {
			home = filepath.Clean(dir)
		}
	}
	path := q.GetPath()
	if path == "" {
		if home == "" {
			return nil, &state.Rejection{Code: "not_found", Message: "this Node has no home directory"}
		}
		path = home
	}
	if !cleanAbs(path) {
		return nil, invalid("path must be an absolute, clean path")
	}
	out, err := listDirs(ctx, path, q.GetHidden(), listLimits)
	if err != nil {
		return nil, err
	}
	out.Home = home
	return proto.Marshal(out)
}

// listDirs lists the subdirectories of path, following links, reading it in
// chunks and stopping at the limits.
func listDirs(ctx context.Context, path string, hidden bool, limits dirsLimits) (*apppb.Directories, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, &state.Rejection{Code: "not_found", Message: "no directory to list at " + truncate(path, 256)}
	}
	defer func() { _ = f.Close() }()
	if st, err := f.Stat(); err != nil || !st.IsDir() {
		return nil, &state.Rejection{Code: "not_found", Message: "not a directory: " + truncate(path, 256)}
	}
	path = realDir(path)
	out := &apppb.Directories{Path: path}
	if parent := filepath.Dir(path); parent != path {
		out.Parent = parent
	}
	seen := 0
	for !out.Partial {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		entries, err := f.ReadDir(dirsChunk)
		for _, e := range entries {
			seen++
			if seen > limits.entries {
				out.Partial = true
				break
			}
			name := e.Name()
			if !hidden && strings.HasPrefix(name, ".") || !utf8.ValidString(name) || !isDir(path, e) {
				continue
			}
			if len(out.Dirs) == limits.dirs {
				out.Partial = true
				break
			}
			out.Dirs = append(out.Dirs, &apppb.DirectoryEntry{Name: name})
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			// What was read stands; the rest could not be.
			out.Partial = true
		}
	}
	slices.SortFunc(out.Dirs, func(x, y *apppb.DirectoryEntry) int {
		return cmp.Or(strings.Compare(strings.ToLower(x.GetName()), strings.ToLower(y.GetName())), strings.Compare(x.GetName(), y.GetName()))
	})
	for _, d := range out.Dirs {
		_, err := os.Lstat(filepath.Join(path, d.GetName(), ".git"))
		d.Repository = err == nil
	}
	return out, nil
}

// isDir reports whether e is a directory, or a link or junction to one; it
// stats only entries that are not plainly a directory or a file.
func isDir(dir string, e fs.DirEntry) bool {
	if e.IsDir() {
		return true
	}
	if e.Type()&(fs.ModeSymlink|fs.ModeIrregular) == 0 {
		return false
	}
	st, err := os.Stat(filepath.Join(dir, e.Name()))
	return err == nil && st.IsDir()
}
