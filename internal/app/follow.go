package app

import (
	"context"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

// followDelay gathers a burst of writes into one read.
const followDelay = 50 * time.Millisecond

// follower watches the agents' files of the transcripts the Node has
// indexed, which are bounded by maxIndexed, so that a turn run outside
// Vandra, as in a terminal, reaches the transcript's readers as it is
// written. Watching a whole history folder would take a descriptor per
// file on some systems; the ledger's pass finds what is new there.
type follower struct {
	mu sync.Mutex
	w  *fsnotify.Watcher // nil before the loop starts, or if watching failed
	// paths are the sessions of each file wanted, and whether it is watched.
	paths map[string]*followed
}

type followed struct {
	sessions map[string]struct{}
	watched  bool
}

func newFollower() *follower { return &follower{paths: map[string]*followed{}} }

// want watches path for session; a file that cannot be watched yet, as
// one not written, is tried again on retry.
func (f *follower) want(session, path string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := f.paths[path]
	if p == nil {
		p = &followed{sessions: map[string]struct{}{}}
		f.paths[path] = p
	}
	p.sessions[session] = struct{}{}
	f.watchLocked(path, p)
}

// drop stops watching path for session.
func (f *follower) drop(session, path string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := f.paths[path]
	if p == nil {
		return
	}
	delete(p.sessions, session)
	if len(p.sessions) > 0 {
		return
	}
	if p.watched && f.w != nil {
		_ = f.w.Remove(path)
	}
	delete(f.paths, path)
}

func (f *follower) watchLocked(path string, p *followed) {
	if !p.watched && f.w != nil {
		p.watched = f.w.Add(path) == nil
	}
}

// retry watches the files wanted but not watched.
func (f *follower) retry() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for path, p := range f.paths {
		f.watchLocked(path, p)
	}
}

// sessions returns the sessions following path. A file removed or renamed
// is no longer watched: it is tried again, for one written anew.
func (f *follower) sessions(path string, gone bool) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := f.paths[path]
	if p == nil {
		return nil
	}
	if gone {
		p.watched = false
		f.watchLocked(path, p)
	}
	out := make([]string, 0, len(p.sessions))
	for s := range p.sessions {
		out = append(out, s)
	}
	return out
}

// all returns every session followed.
func (f *follower) all() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, p := range f.paths {
		for s := range p.sessions {
			out = append(out, s)
		}
	}
	return out
}

// followLoop reads what the followed files gain as they are written, until
// ctx ends. Without a watcher the ledger's pass still catches up.
func (a *App) followLoop(ctx context.Context) {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return
	}
	defer func() { _ = w.Close() }()
	f := a.follower
	f.mu.Lock()
	f.w = w
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.w = nil
		f.mu.Unlock()
	}()
	f.retry()
	changed := map[string]bool{} // path: removed or renamed
	var after <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-w.Events:
			if !ok {
				return
			}
			changed[ev.Name] = changed[ev.Name] || ev.Has(fsnotify.Remove) || ev.Has(fsnotify.Rename)
			if after == nil {
				after = time.After(followDelay)
			}
		case _, ok := <-w.Errors:
			if !ok {
				return
			}
		case <-after:
			after = nil
			for path, gone := range changed {
				for _, s := range f.sessions(path, gone) {
					a.follow(ctx, s)
				}
			}
			clear(changed)
		}
	}
}

// follow tells session's readers what its transcript gained, unless a
// turn of the Node's is running it: that turn tells them, and drops its
// live rows as their items land.
func (a *App) follow(ctx context.Context, session string) {
	a.mu.Lock()
	_, running := a.active[session]
	a.mu.Unlock()
	if running {
		return
	}
	landed, err := a.transcripts.refresh(ctx, session)
	if err != nil || len(landed) == 0 {
		return
	}
	a.transcriptChanged(session)
	a.pokeLedger()
	a.pokeSearch()
	a.pokeScan()
}

// followAll catches up every followed transcript, for writes no watcher
// told of.
func (a *App) followAll(ctx context.Context) {
	a.follower.retry()
	for _, s := range a.follower.all() {
		a.follow(ctx, s)
	}
}
