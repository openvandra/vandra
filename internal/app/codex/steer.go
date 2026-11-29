package codex

import (
	"context"
	"fmt"

	"github.com/Bowl42/vandra/internal/app"
)

// running keeps t as session id's running turn until the returned func.
func (a *Agent) running(id string, t *turn) func() {
	a.mu.Lock()
	if a.live == nil {
		a.live = map[string]*turn{}
	}
	a.live[id] = t
	a.mu.Unlock()
	return func() {
		a.mu.Lock()
		if a.live[id] == t {
			delete(a.live, id)
		}
		a.mu.Unlock()
	}
}

// Steer gives the turn s runs more of the user's words, which Codex takes
// between its steps.
func (a *Agent) Steer(ctx context.Context, s app.SessionRef, prompt app.Prompt) error {
	a.mu.Lock()
	t := a.live[s.ID]
	a.mu.Unlock()
	if t == nil {
		return app.ErrNoTurn
	}
	err := t.r.call(ctx, "turn/steer", map[string]any{
		"threadId":       t.thread,
		"input":          input(prompt, t.skills),
		"expectedTurnId": t.id,
	}, nil)
	if err != nil {
		// Ended, or ending, meanwhile.
		return fmt.Errorf("%w: %w", app.ErrNoTurn, err)
	}
	return nil
}
