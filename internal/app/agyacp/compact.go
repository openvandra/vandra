package agyacp

import (
	"context"
	"errors"

	"github.com/openvandra/vandra/internal/app"
)

func (*Agent) CompactsWithoutChatModel() {}
func (*Agent) SupportsIdleCompact()      {}

// Compact has agy summarize s's context by its own /compact on the session's
// chosen account, which, given nothing more, ends the turn once it has.
func (a *Agent) Compact(ctx context.Context, s app.SessionRef, out app.Output) error {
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
	return classifyTurnError(rt.id, rt.acp.CompactWith(ctx, s, out, "/compact"))
}
