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
	out, err := listDirs(ctx, h.a, path, q.GetHidden(), listLimits)
	if err != nil {
		return nil, err
	}
	out.Home = home
	return proto.Marshal(out)
}

// listDirs lists the subdirectories of path, following links, reading it in
// chunks and stopping at the limits.
func listDirs(ctx context.Context, a *App, path string, hidden bool, limits dirsLimits) (*apppb.Directories, error) {
	filter := newPathFilter(ctx, a)
	checked, err := resolveReadablePath(filter, path)
	if err != nil {
		return nil, err
	}
	if !checked.info.IsDir() {
		return nil, &state.Rejection{Code: "not_found", Message: "not a directory: " + truncate(path, 256)}
	}
	f, err := checked.openDir(ctx, filter)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	path = checked.real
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
			if !hidden && strings.HasPrefix(name, ".") || !utf8.ValidString(name) || !isDir(f, path, e) {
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

// isDir reports whether e, of d at dir, is a directory to list, or a link or
// junction to one; private ones are left out. It follows only entries that
// are not plainly a directory or a file.
func isDir(d openedDir, dir string, e fs.DirEntry) bool {
	full := filepath.Join(dir, e.Name())
	if e.IsDir() {
		info, err := d.root.Lstat(e.Name())
		return err == nil && info.IsDir() && !d.filter.blocked(full, info, true)
	}
	if e.Type()&(fs.ModeSymlink|fs.ModeIrregular) == 0 {
		return false
	}
	checked, err := resolveReadablePath(d.filter, full)
	return err == nil && checked.info.IsDir()
}
