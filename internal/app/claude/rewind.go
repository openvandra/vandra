package claude

import (
	"context"
	"errors"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
)

// PrepareRewind retires a process before the Node changes the conversation
// it runs. Work inherited from another Node stays until it is known done,
// as when a turn asks to replace that process.
func (a *Agent) PrepareRewind(s app.SessionRef) error {
	a.mu.Lock()
	cur := a.procs[s.ID]
	if cur == nil {
		a.mu.Unlock()
		socket, err := a.socket(s.ID)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), adoptTimeout)
		defer cancel()
		h, err := agentprocess.Attach(ctx, socket)
		if errors.Is(err, agentprocess.ErrNotHeld) {
			return nil
		}
		if err != nil {
			return err
		}
		h.Release()
		return errCarriesWork
	}
	if cur.busy || cur.ending != nil || cur.proc == nil ||
		cur.proc.alive() && (cur.proc.isAwake() || cur.proc.isOutstanding() || cur.proc.hasTasks() || cur.retire && !settled(cur)) {
		a.mu.Unlock()
		return errCarriesWork
	}
	cur.busy, cur.ending = true, make(chan struct{})
	a.mu.Unlock()
	return a.finish(s.ID, cur)
}
