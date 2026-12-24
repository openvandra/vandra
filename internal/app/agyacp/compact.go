package agyacp

import (
	"context"

	"github.com/Bowl42/vandra/internal/app"
)

// Compact has agy summarize s's context by its own /compact on the session's
// chosen account, which, given nothing more, ends the turn once it has.
func (a *Agent) Compact(ctx context.Context, s app.SessionRef, out app.Output) error {
	rt, err := a.runtimeFor(ctx, s.Provider)
	if err != nil {
		return err
	}
	rt.cancelIdleReap()
	return classifyTurnError(rt.id, rt.acp.CompactWith(ctx, s, out, "/compact"))
}
