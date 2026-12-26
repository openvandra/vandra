package app

import (
	"context"
	"slices"
	"strings"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// longContextName is the suffix by which Claude Code names a model with
// its 1M-token context, as "opus[1m]".
const longContextName = "[1m]"

// pickedName is the model a bridged request asks for, by its long-context
// name when Claude Code sends it without the "[1m]" suffix and with no beta:
// Claude Code launched with "claude-fable-5-2[1m]" asks for
// "claude-fable-5-2", and with no beta to say so when the model needs none,
// so the name picked would not reach the Node that answers, which knows only
// the names it listed. A session's own picked model wins first; for callers
// outside a session (or requests inside one for another model, such as a
// subagent), a bridge's own listing supplies the suffix when only the "[1m]"
// entry resolves to model itself.
func (a *App) pickedName(ctx context.Context, p *apppb.Provider, session, model string) string {
	if model == "" || strings.HasSuffix(strings.ToLower(model), longContextName) {
		return model
	}
	var picked string
	var offered []*apppb.Model
	_ = a.srv.Update(ctx, func(tx state.Tx) error {
		if session != "" {
			if s, err := loadSession(tx, session); err == nil {
				picked = s.GetModel()
			}
		}
		if p != nil {
			if p.GetExitId() != "" {
				offered, _, _ = exitOffered(tx, p)
			} else {
				offered, _, _ = bridgeOffered(tx, p)
			}
		}
		return nil
	})
	if base, ok := strings.CutSuffix(picked, longContextName); ok && base != "" && base == model {
		return picked
	}
	return offeredLongContext(offered, model)
}

// offeredLongContext restores the "[1m]" suffix when offered does not list
// model itself, but lists model+"[1m]" resolving to model — matching
// natively 1M models requested without the suffix or beta, without widening
// aliases (whose resolved id differs) or distinct models.
func offeredLongContext(offered []*apppb.Model, model string) string {
	var matched string
	for _, m := range offered {
		id := m.GetId()
		if id == model {
			return model
		}
		if base, ok := strings.CutSuffix(id, longContextName); ok && base == model && m.GetResolved() == model {
			matched = id
		}
	}
	if matched != "" {
		return matched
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

// fitBridgeEffort keeps the session's effort for a turn a router moved,
// its first pick or an Exit's fallback, only where that route offers it
// for the model picked: the session's effort was checked against its own
// route and model, not these. An offer not yet known is the answering
// Node's to judge.
func fitBridgeEffort(tx state.Tx, p *apppb.Provider, turn *apppb.BridgeTurn) error {
	if turn.GetEffort() == "" {
		return nil
	}
	var offered []*apppb.Model
	var known bool
	var err error
	if p.GetExitId() != "" {
		offered, known, err = exitOffered(tx, p)
	} else {
		offered, known, err = bridgeOffered(tx, p)
	}
	if err != nil || !known {
		return err
	}
	i := slices.IndexFunc(offered, func(m *apppb.Model) bool { return m.GetId() == turn.GetModel() })
	if i < 0 || !slices.ContainsFunc(offered[i].GetEfforts(), func(e *apppb.Effort) bool { return e.GetId() == turn.GetEffort() }) {
		turn.Effort = ""
	}
	return nil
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
