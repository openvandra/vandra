package claude

import (
	"context"
	"errors"

	"github.com/openvandra/vandra/internal/app"
)

// StopSession ends s's Claude Code, letting it finish writing, and one an
// earlier Node left for it; whatever it carries in the background ends
// with it. The next turn, or StartSession, resumes s anew.
func (a *Agent) StopSession(ctx context.Context, s app.SessionRef) error {
	a.mu.Lock()
	cur := a.procs[s.ID]
	switch {
	case cur == nil && a.closing:
		a.mu.Unlock()
		socket, err := a.socket(s.ID)
		if err != nil {
			return err
		}
		return endLeftover(ctx, socket)
	case cur == nil:
		// One not taken on, if any: its place is held meanwhile, for a turn
		// to wait on.
		cur = &session{retire: true}
		if a.procs == nil {
			a.procs = map[string]*session{}
		}
		a.procs[s.ID] = cur
	case cur.ending != nil:
		a.mu.Unlock()
		select {
		case <-cur.ending:
			return cur.endErr
		case <-ctx.Done():
			return ctx.Err()
		}
	case cur.busy:
		a.mu.Unlock()
		return errors.New("claude: session running a turn")
	}
	cur.busy, cur.ending = true, make(chan struct{})
	a.mu.Unlock()
	return a.finish(s.ID, cur)
}

// StopForArchive ends s's Claude Code only while it has nothing to do and
// nothing scheduled that would wake it.
func (a *Agent) StopForArchive(ctx context.Context, s app.SessionRef) error {
	// Reading the transcript may take a while, so not under the locks.
	checked, seen, err := a.checkWakeups(ctx, s)
	if err != nil {
		return err
	}
	a.mu.Lock()
	cur := a.procs[s.ID]
	if cur == nil || cur.busy || cur.ending != nil || cur.retire || cur.proc == nil || cur.proc != checked || ctx.Err() != nil {
		a.mu.Unlock()
		return errors.New("claude: cannot confirm a resting process")
	}
	process := cur.proc
	process.mu.Lock()
	if process.awake || process.tasks || process.inTurn || process.outstanding || !process.resting ||
		process.wakeups.count > 0 || process.wakeups.seen != seen {
		process.mu.Unlock()
		a.mu.Unlock()
		return errors.New("claude: process has work")
	}
	cur.busy, cur.ending = true, make(chan struct{})
	process.mu.Unlock()
	a.mu.Unlock()
	return a.finish(s.ID, cur)
}

// StartSession starts s's Claude Code at rest, resuming s with what a turn
// gives it, for the next turn to take; one running with that already is
// kept.
func (a *Agent) StartSession(ctx context.Context, s app.SessionRef) error {
	if s.Native == "" {
		return errors.New("claude: no conversation to resume")
	}
	p, err := a.acquire(ctx, s)
	if err != nil {
		return err
	}
	defer a.release(s)
	p.rest(nil)
	return nil
}
