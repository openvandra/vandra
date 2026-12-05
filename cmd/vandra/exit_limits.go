package main

import (
	"context"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/bridge"
	"google.golang.org/protobuf/proto"
)

// BridgeLimits keeps, in memory, what agent saw of its plan answering a
// bridge: its own sign-in's, or an account provider's. Rows are bounded
// by the agents and providers configured, each by app.MaxLimitWindows.
func (e *exitEngines) BridgeLimits(agent string, p *bridge.Provider) func(context.Context, []*apppb.LimitWindow) error {
	id := "home:" + agent
	if p != nil {
		if p.Kind != apppb.ProviderKind_PROVIDER_KIND_ACCOUNT {
			return nil
		}
		id = p.ID
	}
	return func(_ context.Context, windows []*apppb.LimitWindow) error {
		if len(windows) == 0 || len(windows) > app.MaxLimitWindows {
			return nil
		}
		now := time.Now().UnixMilli()
		fresh := make([]*apppb.LimitWindow, 0, app.MaxLimitWindows)
		seen := map[string]bool{}
		for _, w := range windows {
			if !app.ValidLimitWindow(w) || seen[w.GetId()] {
				return nil
			}
			seen[w.GetId()] = true
			w = proto.CloneOf(w)
			w.ObservedAtMs, w.Agent = now, agent
			fresh = append(fresh, w)
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.limits == nil {
			e.limits = map[string]*apppb.ProviderLimits{}
		}
		for _, w := range e.limits[id].GetWindows() {
			if !seen[w.GetId()] && len(fresh) < app.MaxLimitWindows {
				fresh = append(fresh, w)
			}
		}
		e.limits[id] = &apppb.ProviderLimits{Provider: id, Windows: fresh}
		return nil
	}
}

func (e *exitEngines) Plans(_ context.Context, ids []string) []*apppb.ProviderLimits {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []*apppb.ProviderLimits
	for _, id := range ids {
		if row := e.limits[id]; row != nil {
			out = append(out, proto.CloneOf(row))
		}
	}
	return out
}
