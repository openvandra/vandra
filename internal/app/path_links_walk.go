package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"time"
)

// linkDir is what one private directory held when it was read.
type linkDir struct {
	id    fileID
	read  time.Time
	files []uint64
	dirs  []string
	names int
	// partial says the Node could not see all of it.
	partial bool
}

// holds says whether d is still what the directory, now id, holds.
func (d *linkDir) holds(id fileID) bool {
	return d != nil && !d.partial && d.id == id && time.Since(d.read) < privateLinkLimits.kept &&
		time.Unix(0, id.Change).Before(d.read.Add(-privateLinkLimits.settle))
}

var errDirChanged = errors.New("the directory changed meanwhile")

type linkWalk struct {
	app           *App
	last          map[string]*linkDir
	made          *linkIndex
	left          int
	roots, spared map[linkID]bool
	walked        map[linkID]bool
	// moved is a directory that was not there, or not the same, once it was
	// come to: what it held can be elsewhere among those looked in before.
	moved string
}

// linkTries is how often one look begins again for what moved meanwhile.
const linkTries = 3

// walkLinks looks in roots, reading what changed since last.
func walkLinks(ctx context.Context, a *App, roots linkRoots, last *linkIndex) *linkIndex {
	read := 0
	for try := 1; ; try++ {
		x, moved := walkLinksOnce(ctx, a, roots, last)
		read += x.read
		x.read = read
		if moved == "" {
			return x
		}
		if try == linkTries {
			a.noteLinksUnknown(moved, x.failed)
			return x
		}
		last = x
	}
}

// walkLinksOnce is one look, and the directory that moved, if it ended there.
func walkLinksOnce(ctx context.Context, a *App, roots linkRoots, last *linkIndex) (*linkIndex, string) {
	x := &linkIndex{key: roots.key, dirs: make(map[string]*linkDir)}
	w := linkWalk{app: a, made: x, left: privateLinkLimits.entries,
		roots: make(map[linkID]bool), spared: make(map[linkID]bool), walked: make(map[linkID]bool)}
	if last != nil {
		w.last = last.dirs
	}
	for _, root := range roots.roots {
		w.roots[linkOf(root.info)] = true
	}
	// A directory of the Node's own in another, too, is walked by itself.
	for _, root := range roots.own {
		w.spared[linkOf(root.info)] = true
	}
	for _, info := range roots.workspaces {
		w.spared[linkOf(info)] = true
	}
	for i, each := range [][]protectedRoot{roots.roots, roots.own} {
		for _, root := range each {
			if root.info.IsDir() && x.failed == nil {
				w.walk(ctx, root, i == 1)
			}
		}
	}
	x.finish(last, w.moved)
	return x, w.moved
}

// finish makes the files of the directories. What a look cut short did not
// come to is kept from the last: the next begins from there. A directory
// moved, and the one that named it, are read again.
func (x *linkIndex) finish(last *linkIndex, moved string) {
	x.made = time.Now()
	if last != nil && x.failed != nil && len(x.dirs)+len(last.dirs) <= privateLinkLimits.entries {
		dirs := maps.Clone(last.dirs)
		maps.Copy(dirs, x.dirs)
		x.dirs = dirs
	}
	if moved != "" {
		delete(x.dirs, moved)
		delete(x.dirs, filepath.Dir(moved))
	}
	if last != nil && x.read == 0 && len(x.dirs) == len(last.dirs) {
		x.files = last.files
		return
	}
	x.files = make(map[linkID]struct{})
	for _, d := range x.dirs {
		for _, inode := range d.files {
			x.files[linkID{d.id.Dev, inode}] = struct{}{}
		}
	}
}

// fail ends the look: what it did not see is not taken for seen.
func (w *linkWalk) fail(root string, err error, limited bool) {
	w.made.failed, w.made.limited = err, limited
	w.app.noteLinksUnknown(root, err)
}

func (a *App) noteLinksUnknown(dir string, err error) {
	a.notePrivatePath("the private directories could not be looked through; files of several names are not read", dir, err)
}

// change ends the look at a directory that is not the one it was. A root is
// what the rules of this request name, and is not looked for again.
func (w *linkWalk) change(root, dir string) {
	if dir == root {
		w.fail(root, errDirChanged, false)
		return
	}
	w.made.failed, w.moved = errDirChanged, dir
}

// walk looks in root, on its filesystem, leaving out the other roots; own
// spares the workspaces too.
func (w *linkWalk) walk(ctx context.Context, from protectedRoot, own bool) {
	root, top := from.path, linkOf(from.info)
	dirs, before := []string{root}, w.left
	for len(dirs) > 0 {
		dir := dirs[len(dirs)-1]
		dirs = dirs[:len(dirs)-1]
		if ctx.Err() != nil {
			w.fail(root, fmt.Errorf("not done in %v", privateLinkLimits.wait), true)
			return
		}
		info, err := os.Lstat(dir)
		if absentPath(err) || err == nil && !info.IsDir() {
			w.change(root, dir)
			return
		}
		if errors.Is(err, fs.ErrPermission) {
			w.unseen(root, err)
			continue
		}
		if err != nil {
			w.fail(root, err, false)
			return
		}
		stamp, _ := fileStamp(nil, info)
		id := linkID{stamp.Dev, stamp.Inode}
		if dir == root {
			if id != top {
				w.fail(root, errDirChanged, false)
				return
			}
		} else if id.dev != top.dev || w.roots[id] || own && w.spared[id] {
			continue
		}
		if w.walked[id] {
			continue
		}
		w.walked[id] = true
		d := w.last[dir]
		if !d.holds(stamp) {
			d, err = w.read(ctx, root, dir, id)
			if errors.Is(err, errDirChanged) {
				w.change(root, dir)
				return
			}
			if err != nil {
				if ctx.Err() != nil {
					err = fmt.Errorf("not done in %v", privateLinkLimits.wait)
				}
				w.fail(root, err, ctx.Err() != nil)
				return
			}
			if d == nil {
				continue
			}
			w.made.read++
		}
		if w.left -= d.names; w.left < 0 {
			w.fail(root, fmt.Errorf("more than %d entries, %d of them here", privateLinkLimits.entries, before-w.left), true)
			return
		}
		w.made.dirs[dir] = d
		for _, name := range d.dirs {
			dirs = append(dirs, filepath.Join(dir, name))
		}
	}
}

// unseen notes a directory the Node may not look in. Its files are private
// by their own names alone. To take it for a failure would refuse every
// file of several names wherever the system keeps one private directory
// from the Node, as macOS does by default.
func (w *linkWalk) unseen(root string, err error) {
	w.app.notePrivatePath("part of a private directory cannot be looked in; other names of the files there are not known", root, err)
}

// openPrivateDir is openNoWait; tests take what holds or fails.
var openPrivateDir = openNoWait

// read is what the directory at dir, which was id, holds; none if the Node
// may not look in it.
func (w *linkWalk) read(ctx context.Context, root, dir string, id linkID) (*linkDir, error) {
	d := &linkDir{read: time.Now()}
	f, err := openPrivateDir(dir)
	if absentPath(err) {
		return nil, errDirChanged
	}
	if errors.Is(err, fs.ErrPermission) {
		if now, err := os.Lstat(dir); err != nil || linkOf(now) != id {
			return nil, errDirChanged
		}
		w.unseen(root, err)
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || linkOf(info) != id {
		return nil, errDirChanged
	}
	d.id, _ = fileStamp(f, info)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		entries, err := f.ReadDir(dirsChunk)
		d.names += len(entries)
		for _, e := range entries {
			if e.IsDir() {
				d.dirs = append(d.dirs, e.Name())
				continue
			}
			if !e.Type().IsRegular() {
				continue
			}
			info, err := e.Info()
			if errors.Is(err, fs.ErrPermission) {
				w.unseen(root, err)
				d.partial = true
				continue
			}
			if absentPath(err) {
				continue
			}
			if err != nil {
				return nil, err
			}
			// Every file, not only those of several names: one can be given
			// another later, which its directory does not tell.
			d.files = append(d.files, linkOf(info).inode)
		}
		if errors.Is(err, io.EOF) || d.names > w.left {
			return d, nil
		}
		if absentPath(err) {
			return nil, errDirChanged
		}
		if errors.Is(err, fs.ErrPermission) {
			w.unseen(root, err)
			d.partial = true
			return d, nil
		}
		if err != nil {
			return nil, err
		}
	}
}
