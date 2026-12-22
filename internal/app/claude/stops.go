package claude

import (
	"context"
	"errors"

	"github.com/Bowl42/vandra/internal/app"
)

// StopSession ends s's Claude Code, letting it finish writing, and one an
// earlier Node left for it; whatever it carries in the background ends
// with it. The next turn, or StartSession, resumes s anew.
func (a *Agent) StopSession(ctx context.Context, s app.SessionRef) error {
	return a.stopSession(ctx, s, false)
}

func (a *Agent) StopForArchive(ctx context.Context, session app.SessionRef) error {
	return a.stopSession(ctx, session, true)
}

func (a *Agent) stopSession(ctx context.Context, s app.SessionRef, idleOnly bool) error {
	a.mu.Lock()
	cur := a.procs[s.ID]
	if idleOnly {
		if cur == nil || cur.busy || cur.ending != nil || cur.retire || cur.proc == nil || ctx.Err() != nil {
			a.mu.Unlock()
			return errors.New("claude: cannot confirm a resting process")
		}
		process := cur.proc
		process.mu.Lock()
		if process.awake || process.tasks || process.inTurn || process.outstanding || !process.resting {
			process.mu.Unlock()
			a.mu.Unlock()
			return errors.New("claude: process has work")
		}
		cur.busy, cur.ending = true, make(chan struct{})
		process.mu.Unlock()
		a.mu.Unlock()
		a.finish(s.ID, cur)
		return nil
	}
	switch {
	case cur == nil:
		a.mu.Unlock()
		socket, err := a.socket(s.ID)
		if err != nil {
			return err
		}
		return endLeftover(ctx, socket)
	case cur.ending != nil:
		a.mu.Unlock()
		select {
		case <-cur.ending:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	case cur.busy:
		a.mu.Unlock()
		return errors.New("claude: session running a turn")
	}
	cur.busy, cur.ending = true, make(chan struct{})
	a.mu.Unlock()
	a.finish(s.ID, cur)
	return nil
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
