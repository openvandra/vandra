package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// foundPaths tells which paths found under a readable directory, relative
// to it, may be named. It looks at each directory once.
type foundPaths struct {
	filter *pathFilter
	dir    string
	hidden map[string]bool
	// root is dir as it was opened, for listed.
	root *os.Root
}

func newFoundPaths(filter *pathFilter, dir string) *foundPaths {
	return &foundPaths{filter: filter, dir: dir, hidden: map[string]bool{dir: false}}
}

func (p *foundPaths) named(rel string) bool {
	full := filepath.Join(p.dir, filepath.FromSlash(rel))
	return !p.filter.blockedName(full) && !p.hides(filepath.Dir(full))
}

// listed says whether a file found may be told of: it is in the directory
// that was checked, whatever another program looked in, and is not a link
// to a private one, or to none.
func (p *foundPaths) listed(rel string) bool {
	if !p.named(rel) {
		return false
	}
	info, err := p.root.Lstat(filepath.FromSlash(rel))
	if err != nil {
		return false
	}
	full := filepath.Join(p.dir, filepath.FromSlash(rel))
	if info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		_, err := resolveReadablePath(p.filter, full)
		return err == nil
	}
	return !p.filter.blocked(full, info, true)
}

func (p *foundPaths) hides(dir string) bool {
	hidden, known := p.hidden[dir]
	if known {
		return hidden
	}
	parent := filepath.Dir(dir)
	hidden = parent == dir || p.hides(parent) || p.filter.blockedName(dir)
	if !hidden {
		// One gone, as of a file deleted since, has its name alone.
		info, err := pathStat(dir)
		hidden = err == nil && p.filter.blocked(dir, info, true)
	}
	p.hidden[dir] = hidden
	return hidden
}

// readable says whether what a named file holds may be told, too: not of
// one that is also a private file.
func (p *foundPaths) readable(ctx context.Context, rel string) bool {
	if !p.named(rel) {
		return false
	}
	full := filepath.Join(p.dir, filepath.FromSlash(rel))
	info, err := os.Lstat(full)
	if err != nil || !info.Mode().IsRegular() {
		return true // gone, or a link, of which only the target's name is told
	}
	if p.filter.blocked(full, info, true) {
		return false
	}
	if _, counted := linkCount(nil, info); counted {
		return p.filter.checkLinks(ctx, nil, info) == nil
	}
	f, _, err := openRegular(full)
	if err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	defer func() { _ = f.Close() }()
	return p.filter.checkLinks(ctx, f, info) == nil
}

// blockedName checks p by its spelling alone.
func (g *pathFilter) blockedName(p string) bool {
	name := foldPath(p)
	return g.names[name] || g.ownNames[name] || matchesPrefix(name, g.prefixes)
}

// readableDir is the directory at path, if what is in it may be told.
func (a *App) readableDir(ctx context.Context, path string) (*pathFilter, readablePath, error) {
	filter := newPathFilter(ctx, a)
	checked, err := resolveReadablePath(filter, path)
	if err == nil && !checked.info.IsDir() {
		err = invalid("not a directory: " + truncate(path, 256))
	}
	return filter, checked, err
}

// same says whether p, resolved again, is the directory it was.
func (p readablePath) same(now readablePath) bool {
	return p.real == now.real && os.SameFile(p.info, now.info)
}

// pathspecs has git leave out what is private under top.
func (g *pathFilter) pathspecs(top string) []string {
	var specs []string
	seen := make(map[string]bool)
	add := func(magic, p, end string, escape bool) {
		rel, ok := relativeUnder(top, p)
		if !ok {
			return
		}
		if escape {
			rel = pathspecEscapes.Replace(rel)
		}
		if spec := ":(" + magic + ")" + rel + end; !seen[spec] {
			seen[spec] = true
			specs = append(specs, spec)
		}
	}
	for _, p := range g.paths {
		add("top,exclude,literal,icase", p, "", false)
	}
	for _, p := range g.starts {
		add("top,exclude,icase", p, "*", true)
	}
	return specs
}

var pathspecEscapes = strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`)

// relativeUnder is p relative to top, "/"-separated, if it is under it by
// either's spelling.
func relativeUnder(top, p string) (string, bool) {
	for _, pair := range [][2]string{{top, p}, {foldPath(top), foldPath(p)}} {
		rel, err := filepath.Rel(pair[0], pair[1])
		if err == nil && rel != "." && filepath.IsLocal(rel) {
			return filepath.ToSlash(rel), true
		}
	}
	return "", false
}
