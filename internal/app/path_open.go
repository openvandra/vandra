package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"

	"github.com/openvandra/keywire/go/state"
)

// readablePath is a path that may be read, and what it named when checked.
type readablePath struct {
	path, real string
	info       os.FileInfo
}

func pathForbidden() error {
	return &state.Rejection{Code: "forbidden", Message: "path is not readable"}
}

func resolveReadablePath(filter *pathFilter, path string) (readablePath, error) {
	if filter == nil || !filter.addressable(path) {
		return readablePath{}, pathForbidden()
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		if filter.hides(path) {
			return readablePath{}, pathForbidden()
		}
		return readablePath{}, &state.Rejection{Code: "not_found", Message: "no file or directory at " + truncate(path, 256)}
	}
	real = filepath.Clean(real)
	named := real
	if runtime.GOOS == "windows" {
		named = windowsFilesystemPath(real)
	}
	if !filter.addressable(named) {
		return readablePath{}, pathForbidden()
	}
	info, err := pathStat(real)
	if err != nil || filter.blocked(real, info, false) || path != real && filter.blocked(path, info, false) || filter.blockedAlias(real, info) {
		return readablePath{}, pathForbidden()
	}
	return readablePath{path, real, info}, nil
}

// recheck matches the opened object against both the original decision and a
// fresh resolution. A stable leaf name alone says nothing about its parents.
func (p readablePath) recheck(ctx context.Context, before *pathFilter, f *os.File, st os.FileInfo) (*pathFilter, error) {
	if !os.SameFile(p.info, st) {
		return nil, pathForbidden()
	}
	// A protected link may have changed even when the requested path did not.
	after := newPathFilter(ctx, before.app)
	now, err := resolveReadablePath(after, p.path)
	if err != nil || now.real != p.real || !os.SameFile(st, now.info) || after.blockedOpen(f, st) {
		return nil, pathForbidden()
	}
	if st.Mode().IsRegular() {
		// The count from before the open would miss a link made since.
		if st, err = f.Stat(); err != nil {
			return nil, pathForbidden()
		}
		if err := after.checkLinks(ctx, f, st); err != nil {
			return nil, err
		}
	}
	return after, nil
}

// openReadable opens the regular file at path, absolute, for a reader
// outside this machine. Every reader of a path it is given goes through it.
// A failure to open that says nothing about the path is returned as it is.
func (a *App) openReadable(ctx context.Context, path string) (readablePath, *os.File, os.FileInfo, error) {
	filter := newPathFilter(ctx, a)
	checked, err := resolveReadablePath(filter, path)
	if err != nil {
		return readablePath{}, nil, nil, err
	}
	f, info, err := checked.open(ctx, filter)
	return checked, f, info, err
}

func (p readablePath) open(ctx context.Context, filter *pathFilter) (*os.File, os.FileInfo, error) {
	if !p.info.Mode().IsRegular() {
		return nil, nil, &state.Rejection{Code: "not_found", Message: "not a file: " + truncate(p.path, 256)}
	}
	f, info, err := openRegular(p.real)
	if err != nil {
		return nil, nil, err
	}
	if _, err := p.recheck(ctx, filter, f, info); err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	return f, info, nil
}

// openedDir is a directory open to list, with the filter for its entries.
type openedDir struct {
	*os.File
	root   *os.Root
	info   os.FileInfo
	filter *pathFilter
}

func (d openedDir) Close() {
	_ = d.File.Close()
	_ = d.root.Close()
}

func (p readablePath) openDir(ctx context.Context, filter *pathFilter) (openedDir, error) {
	missing := &state.Rejection{Code: "not_found", Message: "no directory at " + truncate(p.path, 256)}
	name := p.real
	if runtime.GOOS != "windows" {
		// Through its own entry, a pipe put in the directory's place fails
		// at once instead of holding the open.
		name += "/."
	}
	root, err := os.OpenRoot(name)
	if err != nil {
		return openedDir{}, missing
	}
	f, err := root.Open(".")
	if err != nil {
		_ = root.Close()
		return openedDir{}, missing
	}
	d := openedDir{File: f, root: root}
	if d.info, err = f.Stat(); err != nil || !d.info.IsDir() {
		d.Close()
		return openedDir{}, missing
	}
	if d.filter, err = p.recheck(ctx, filter, f, d.info); err != nil {
		d.Close()
		return openedDir{}, err
	}
	return d, nil
}
