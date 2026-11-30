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
	a.mu.Lock()
	cur := a.procs[s.ID]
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
