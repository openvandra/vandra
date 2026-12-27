package agyacp

import (
	"context"
	"errors"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acpagent"
)

// History never imports sessions from the installation shared with the terminal.
// The Node already keeps the sessions created through this plugin.
func (a *Agent) History(context.Context, int) ([]app.Past, error) { return nil, nil }

// Transcript reads only this plugin's recordings for s's native session,
// without loading native history, checking account ownership, or querying any
// running agy process. Account ownership is enforced by Turn, Compact, and
// Reattach.
func (a *Agent) Transcript(s app.SessionRef) app.Transcript {
	native := s.Native
	if native == "" {
		native = s.ID
	}
	return acpagent.SavedTranscript(a.dir, native)
}

// Turn resumes only sessions previously recorded by this plugin for the same
// account, routed strictly to the account named by s.Provider (or the default
// login when nil).
func (a *Agent) Turn(ctx context.Context, s app.SessionRef, p app.Prompt, out app.Output) error {
	id, err := accountIDOf(s.Provider)
	if err != nil {
		return err
	}
	if s.Native != "" {
		authorized, settle := a.checkSessionOwner(s.Native, id)
		if !authorized {
			return errors.New("agy-acp: session does not belong to this account")
		}
		if settle {
			a.settlePendingOwnership(ctx, s.Native, id)
		}
	}
	rt, lock, err := a.runtimeFor(ctx, id, true)
	if err != nil {
		return err
	}
	defer releaseAccount(lock)
	rt.cancelIdleReap()
	return classifyTurnError(rt.id, rt.acp.Turn(ctx, s, p, out))
}
