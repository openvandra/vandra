package app

import (
	"context"
	"strings"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
)

// longContextName is the suffix by which Claude Code names a model with
// its 1M-token context, as "opus[1m]".
const longContextName = "[1m]"

// pickedName is the model a request of session's asks for, by the name
// picked for session: Claude Code launched with "claude-fable-5-2[1m]"
// asks for "claude-fable-5-2", and with no beta to say so when the model
// needs none, so the name picked would not reach the Node that answers,
// which knows only the names it listed.
func (a *App) pickedName(ctx context.Context, session, model string) string {
	var picked string
	_ = a.srv.Update(ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, session)
		if err == nil {
			picked = s.GetModel()
		}
		return nil
	})
	if base, ok := strings.CutSuffix(picked, longContextName); ok && base != "" && base == model {
		return picked
	}
	return model
}

// pickedEffort is authoritative even when empty: the lender's default is
// independent of the borrowing CLI's defaults and supported effort ids.
func (a *App) pickedEffort(ctx context.Context, session string, turn *apppb.BridgeTurn) error {
	return a.srv.Update(ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, session)
		if err != nil {
			return err
		}
		if s.GetProvider() == "" {
			return nil
		}
		p, err := loadProvider(tx, s.GetProvider())
		if err != nil {
			return err
		}
		if p.GetKind() == apppb.ProviderKind_PROVIDER_KIND_BRIDGE {
			turn.Effort = s.GetEffort()
		}
		return nil
	})
}

// bridgeEffort passes only ids the borrowing agent declares it can express.
// The saved choice is applied unchanged when its request reaches the bridge.
func (a *App) bridgeEffort(agent string, r *SessionRef) {
	if r.Provider == nil || !r.Provider.Bridged || r.Effort == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, m := range a.models[agent] {
		for _, e := range m.GetEfforts() {
			if e.GetId() == r.Effort {
				return
			}
		}
	}
	r.Effort = ""
}
