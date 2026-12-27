//go:build !windows

package agyacp

import (
	"context"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acpagent"
)

var _ app.Reattacher = (*Agent)(nil)

// Detach marks the agent closed, cancels and waits for any active sign-ins,
// ends in-flight plan reads, and lets go of every account's holder that has
// a turn running (or closes idle processes cleanly).
func (a *Agent) Detach() {
	cancels, list := a.beginShutdown()
	for _, cancel := range cancels {
		cancel()
	}
	a.signInWG.Wait()
	for _, rt := range list {
		rt.cancelIdleReap()
		rt.plan.Close()
		rt.acp.Detach()
	}
}

// Reattach follows a turn left running by an earlier Node on the session's
// exact account, never falling back to the default login.
func (a *Agent) Reattach(ctx context.Context, s app.SessionRef, out app.Output) error {
	id, err := accountIDOf(s.Provider)
	if err != nil {
		return err
	}
	if s.Native != "" {
		path := acpagent.SavedTranscript(a.dir, s.Native).Path
		if owner, exists := acpagent.RecordingAccount(path); exists && owner != id {
			return app.ErrNoTurn
		}
	}
	rt, lock, done, err := a.enterRuntime(ctx, id, false, (*accountRuntime).beginACP)
	if err != nil {
		return err
	}
	defer releaseAccount(lock)
	defer done()
	return classifyTurnError(rt.id, rt.acp.Reattach(ctx, s, out))
}
