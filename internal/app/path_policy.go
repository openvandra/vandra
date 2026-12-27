package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// A request snapshots the identity of each existing protected root. Keep the
// names too: a link under a private name can lead out of the private tree.
type pathFilter struct {
	app      *App
	names    map[string]bool
	paths    []string // the names of the rules, as they are spelled
	roots    []protectedRoot
	prefixes []string
	starts   []string // the prefixes, as they are spelled
	scans    map[string][]string
	err      error

	// The Node's own directories are private but for the workspaces in them.
	ownNames   map[string]bool
	own        []protectedRoot
	state      os.FileInfo
	workspaces []os.FileInfo

	ctx      context.Context // of the one request the snapshot is for
	hosts    map[string]bool
	links    *linkIndex
	linksErr error
}

type protectedRoot struct {
	path string
	info os.FileInfo
}

func foldPath(p string) string {
	if runtime.GOOS == "windows" {
		p = windowsFilesystemPath(p)
	}
	// A prefix need not exist, so identity alone cannot discover the
	// matching names. Avoid Unicode normalization on ordinary ASCII paths.
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		for i := 0; i < len(p); i++ {
			if p[i] >= 0x80 {
				folded := cases.Fold().String(p)
				if runtime.GOOS == "darwin" {
					return norm.NFD.String(folded)
				}
				return folded
			}
		}
	}
	return strings.ToLower(p)
}

func absentPath(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || slices.ContainsFunc(absentErrors, func(absent error) bool { return errors.Is(err, absent) })
}

const protectedByName = "a private path cannot be inspected and is protected by its name alone"

// add protects p by name and, where it can be inspected, by identity. One
// rule the Node may not inspect, such as another account's directory, keeps
// its name and does not stop the others. Any other failure does: what p is
// could then not be told from an ordinary file.
func (g *pathFilter) add(p string) {
	if p == "" {
		return
	}
	p = filepath.Clean(p)
	g.name(p)
	info, err := pathStat(p)
	if absentPath(err) {
		return
	}
	if errors.Is(err, fs.ErrPermission) {
		g.app.notePrivatePath(protectedByName, p, err)
	} else if err != nil {
		if g.err == nil {
			g.err = fmt.Errorf("private path %s: %w", p, err)
		}
		return
	}
	real := resolveCanonical(p)
	if real != p {
		g.name(real)
	}
	if err == nil {
		g.roots = append(g.roots, protectedRoot{real, info})
	}
}

func (g *pathFilter) name(p string) {
	g.names[foldPath(p)] = true
	g.paths = append(g.paths, p)
}

// addOwn protects a directory of the Node's own. The Node cannot work
// without it, so one that cannot be inspected leaves nothing to rely on.
func (g *pathFilter) addOwn(p string) os.FileInfo {
	real := resolveCanonical(p)
	g.ownNames[foldPath(real)] = true
	g.paths = append(g.paths, real)
	info, err := pathStat(real)
	if err != nil {
		if !absentPath(err) && g.err == nil {
			g.err = fmt.Errorf("private path %s: %w", real, err)
		}
		return nil
	}
	g.own = append(g.own, protectedRoot{real, info})
	return info
}

func (g *pathFilter) addPrefix(dir, name string) {
	p := filepath.Join(dir, name)
	parent := filepath.Dir(p)
	g.prefixes = append(g.prefixes, foldPath(p))
	g.starts = append(g.starts, p)
	g.scans[parent] = append(g.scans[parent], filepath.Base(p))
}

func matchesPrefix(s string, prefixes []string) bool {
	for _, prefix := range prefixes {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}
	return false
}

// A prefix can match several links. Inspect only the direct children of
// each prefix parent, once, and never authorize from a partial scan.
func (g *pathFilter) scanPrefixes() error {
	parents := make(map[string][]string)
	for dir, prefixes := range g.scans {
		parent := resolveCanonical(dir)
		for _, prefix := range prefixes {
			if parent != dir {
				p := filepath.Join(parent, prefix)
				g.prefixes = append(g.prefixes, foldPath(p))
				g.starts = append(g.starts, p)
			}
			if folded := foldPath(prefix); !slices.Contains(parents[parent], folded) {
				parents[parent] = append(parents[parent], folded)
			}
		}
	}
	for dir, prefixes := range parents {
		if err := g.scanParent(dir, prefixes, pathReadLimits.scan); err != nil {
			return fmt.Errorf("private prefixes in %s: %w", dir, err)
		}
	}
	return g.err
}

// A parent the Node may not list keeps its prefixes by name, as add does.
func (g *pathFilter) scanParent(dir string, prefixes []string, remaining int) error {
	byName := func(err error) error {
		for _, prefix := range prefixes {
			g.app.notePrivatePath(protectedByName, filepath.Join(dir, prefix)+"*", err)
		}
		return nil
	}
	info, err := pathStat(dir)
	if absentPath(err) || err == nil && !info.IsDir() {
		return nil
	}
	if errors.Is(err, fs.ErrPermission) {
		return byName(err)
	}
	if err != nil {
		return err
	}
	f, err := openNoWait(dir)
	if errors.Is(err, fs.ErrPermission) {
		return byName(err)
	}
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if st, err := f.Stat(); err != nil || !os.SameFile(info, st) {
		return errors.New("directory changed during open")
	}
	for {
		names, err := f.Readdirnames(dirsChunk)
		remaining -= len(names)
		if remaining < 0 {
			return fmt.Errorf("scan limit of %d entries exceeded", pathReadLimits.scan)
		}
		for _, name := range names {
			if matchesPrefix(foldPath(name), prefixes) {
				g.add(filepath.Join(dir, name))
			}
		}
		if errors.Is(err, io.EOF) {
			if now, err := pathStat(dir); err != nil || !os.SameFile(info, now) {
				return errors.New("directory changed during scan")
			}
			return nil
		}
		if errors.Is(err, fs.ErrPermission) {
			return byName(err)
		}
		if err != nil {
			return err
		}
	}
}

func sameAsRoot(st os.FileInfo, roots []protectedRoot) bool {
	return slices.ContainsFunc(roots, func(root protectedRoot) bool { return os.SameFile(root.info, st) })
}

func sameAsAny(st os.FileInfo, roots []os.FileInfo) bool {
	return slices.ContainsFunc(roots, func(root os.FileInfo) bool { return os.SameFile(root, st) })
}

// For a plain child read relative to a checked directory handle, the
// ancestors have already been checked. Links require a full walk.
func (g *pathFilter) blocked(p string, st os.FileInfo, child bool) bool {
	if g == nil || st == nil {
		return true
	}
	name := foldPath(p)
	if matchesPrefix(name, g.prefixes) {
		return true
	}
	workspace := false
	for {
		if g.names[name] || sameAsRoot(st, g.roots) {
			return true
		}
		if !workspace && (g.ownNames[name] || sameAsRoot(st, g.own)) {
			return true
		}
		if child {
			return false
		}
		workspace = workspace || sameAsAny(st, g.workspaces)
		parent := filepath.Dir(p)
		if parent == p {
			return false
		}
		p, name = parent, filepath.Dir(name)
		var err error
		st, err = pathStat(p)
		if err != nil || !st.IsDir() {
			return true
		}
	}
}

// hides says whether a path that does not resolve is under a private one:
// that it is missing is then not told either.
func (g *pathFilter) hides(p string) bool {
	if g == nil {
		return true
	}
	for {
		if g.blockedName(p) {
			return true
		}
		if info, err := pathStat(p); err == nil {
			real, err := filepath.EvalSymlinks(p)
			return err != nil || g.blocked(real, info, false) || p != real && g.blocked(p, info, false)
		}
		parent := filepath.Dir(p)
		if parent == p {
			return false
		}
		p = parent
	}
}

// addressable refuses the names that reach a file past its directories, for
// which its parents say nothing: open descriptors and file numbers, and
// shares of this machine.
func (g *pathFilter) addressable(p string) bool {
	if runtime.GOOS == "windows" {
		return windowsReadPath(p) && !g.ownShare(p)
	}
	if runtime.GOOS == "linux" {
		return true // descriptors are links there, resolved like any other
	}
	name := foldPath(p)
	for _, dir := range []string{"/dev", "/.vol"} {
		if name == dir || strings.HasPrefix(name, dir+"/") {
			return false
		}
	}
	return true
}

// blockedOpen checks an open file by the name the system has for it. A
// descriptor or a mapped drive has the file's identity, but not its parents.
func (g *pathFilter) blockedOpen(f *os.File, st os.FileInfo) bool {
	name, err := openedName(f)
	if err != nil {
		g.app.notePrivatePath("the system does not tell where an open file is; blocking file reads", "", err)
		return true
	}
	if !g.addressable(name) {
		return true
	}
	info, err := pathStat(name)
	return err != nil || !os.SameFile(info, st) || g.blocked(name, info, false)
}
