package app

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/openvandra/keywire/go/state"
)

// linkLimits bound the look for the files in the private directories.
type linkLimits struct {
	// entries is how many names all of them together may hold.
	entries int
	// wait is how long one look may take, and one request may wait.
	wait time.Duration
	// settle is how far a directory's time of change may trail the clock: one
	// changed that shortly before it was read is read again.
	settle time.Duration
	// kept is how long what a directory held is used, for a filesystem that
	// does not tell that it changed.
	kept time.Duration
	// again is how long after a look that came to its limits the next is.
	again time.Duration
}

var privateLinkLimits = linkLimits{entries: 500_000, wait: 10 * time.Second, settle: 2 * time.Second, kept: 5 * time.Minute, again: time.Minute}

type linkID struct{ dev, inode uint64 }

// linkIndex is the files in the private directories, as one look found them.
// It does not change once made.
type linkIndex struct {
	key   string
	look  uint64
	made  time.Time
	dirs  map[string]*linkDir
	files map[linkID]struct{}
	// failed is why some files may be missing; limited, that the same would
	// come of looking again soon.
	failed  error
	limited bool
	// read counts the directories read, not known from before.
	read int
}

// linkRoots are the directories to look in, for one set of rules.
type linkRoots struct {
	key        string
	roots, own []protectedRoot
	workspaces []os.FileInfo
}

// linkIndexer keeps the latest index. Every look asks each private directory
// whether it changed since it was read: a file named in one, or a directory
// moved into one, changes it. Files elsewhere, however new, need no other.
type linkIndexer struct {
	mu    sync.Mutex
	looks uint64
	last  *linkIndex
	now   *linkLook
}

// linkLook is a look going on. It is nobody's own: it goes on when the
// request that began it is gone.
type linkLook struct {
	began time.Time
	done  chan struct{}
}

// errLinksUnknown refuses a file whose other names could not all be told
// from private ones.
var errLinksUnknown = &state.Rejection{Code: "forbidden", Message: "this file has other names, and it could not be checked that none of them is private"}

// checkLinks refuses a file that is also a private one under another name.
// Files of several names are ordinary: package managers and backups make
// them. Only those pay for the check.
func (g *pathFilter) checkLinks(ctx context.Context, f *os.File, info os.FileInfo) error {
	count, ok := linkCount(f, info)
	if !ok {
		return errLinksUnknown
	}
	if count <= 1 { // zero where the filesystem does not count them
		return nil
	}
	names, err := linkNames(f)
	if err == nil {
		return g.checkNames(names, count, info)
	}
	if !errors.Is(err, errors.ErrUnsupported) {
		return errLinksUnknown
	}
	id, ok := fileStamp(f, info)
	if !ok {
		return errLinksUnknown
	}
	return g.checkIndex(ctx, linkID{id.Dev, id.Inode})
}

func (g *pathFilter) checkNames(names []string, count uint64, info os.FileInfo) error {
	if uint64(len(names)) < count {
		return errLinksUnknown
	}
	for _, name := range names {
		if st, err := pathStat(name); err != nil || !os.SameFile(st, info) {
			return errLinksUnknown
		}
		if g.blocked(name, info, false) {
			return pathForbidden()
		}
	}
	return nil
}

func (g *pathFilter) checkIndex(ctx context.Context, id linkID) error {
	// One request looks once: its entries share what was found, or that
	// nothing was.
	if g.links == nil && g.linksErr == nil {
		x := &linkIndexer{}
		if g.app != nil {
			x = &g.app.privateLinks
		}
		g.links, g.linksErr = x.index(ctx, g.app, g.linkRoots())
	}
	if g.linksErr != nil {
		return g.linksErr
	}
	if _, private := g.links.files[id]; private {
		return pathForbidden()
	}
	if g.links.failed != nil {
		return errLinksUnknown
	}
	return nil
}

func (g *pathFilter) linkRoots() linkRoots {
	r := linkRoots{roots: g.roots, own: g.own, workspaces: g.workspaces}
	var b strings.Builder
	add := func(path string, info os.FileInfo) {
		// A file among the roots is known by its identity, and is often
		// replaced; it holds nothing to look in.
		if info.IsDir() {
			id := linkOf(info)
			b.WriteString(path + "\x00" + strconv.FormatUint(id.dev, 36) + ":" + strconv.FormatUint(id.inode, 36) + "\x00")
		}
	}
	for _, roots := range [][]protectedRoot{r.roots, r.own} {
		for _, root := range roots {
			add(root.path, root.info)
		}
		b.WriteByte(0)
	}
	for _, info := range r.workspaces {
		add("", info)
	}
	r.key = b.String()
	return r
}

func linkOf(info os.FileInfo) linkID {
	id, _ := fileStamp(nil, info)
	return linkID{id.Dev, id.Inode}
}

// index is what a look begun after this call finds. Those who ask while one
// goes on wait for it and share the next, so none waits for more than two,
// nor longer than the limit.
func (x *linkIndexer) index(ctx context.Context, a *App, roots linkRoots) (*linkIndex, error) {
	late := time.NewTimer(privateLinkLimits.wait)
	defer late.Stop()
	x.mu.Lock()
	defer x.mu.Unlock()
	asked := x.looks
	for {
		if last := x.last; last != nil && last.key == roots.key &&
			(last.look > asked || last.limited && time.Since(last.made) < privateLinkLimits.again) {
			return last, nil
		}
		if x.now == nil {
			x.begin(a, roots)
		}
		look := x.now
		if time.Since(look.began) > privateLinkLimits.wait {
			return nil, errLinksUnknown // held by a filesystem that does not answer
		}
		x.mu.Unlock()
		var err error
		select {
		case <-look.done:
		case <-ctx.Done():
			err = ctx.Err()
		case <-late.C:
			err = errLinksUnknown
		}
		x.mu.Lock()
		if err != nil {
			return nil, err
		}
	}
}

// begin starts a look; x.mu is held.
func (x *linkIndexer) begin(a *App, roots linkRoots) {
	x.looks++
	number, last, look := x.looks, x.last, &linkLook{began: time.Now(), done: make(chan struct{})}
	x.now = look
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), privateLinkLimits.wait)
		defer cancel()
		made := walkLinks(ctx, a, roots, last)
		made.look = number
		x.mu.Lock()
		defer x.mu.Unlock()
		x.last, x.now = made, nil
		close(look.done)
	}()
}
