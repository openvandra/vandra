//go:build !windows

package agyacp

import (
	"context"

	"github.com/Bowl42/vandra/internal/app"
)

var _ app.Reattacher = (*Agent)(nil)

// Detach ends any in-flight plan reads and lets go of every account's holder
// that has a turn running, or closes idle processes cleanly.
func (a *Agent) Detach() {
	a.mu.Lock()
	list := make([]*accountRuntime, 0, len(a.accounts)+1)
	list = append(list, a.defaultRT)
	for id, rt := range a.accounts {
		list = append(list, rt)
		delete(a.accounts, id)
	}
	a.mu.Unlock()
	for _, rt := range list {
		rt.cancelIdleReap()
		rt.plan.Close()
		rt.acp.Detach()
	}
}

// Reattach follows a turn left running by an earlier Node on the session's
// exact account, never falling back to the default login.
func (a *Agent) Reattach(ctx context.Context, s app.SessionRef, out app.Output) error {
	rt, err := a.runtimeForReattach(ctx, s.Provider)
	if err != nil {
		return err
	}
	rt.cancelIdleReap()
	return classifyTurnError(rt.id, rt.acp.Reattach(ctx, s, out))
}
