package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/bridge"
	"google.golang.org/protobuf/proto"
)

// BridgeLimits keeps what agent saw of its plan answering a
// bridge: its own sign-in's, or an account provider's. Rows are bounded
// to 256 rows, each with app.MaxLimitWindows windows.
func (e *exitEngines) BridgeLimits(agent string, p *bridge.Provider) func(context.Context, []*apppb.LimitWindow) error {
	if e.database == nil {
		return nil
	}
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
		var previous *apppb.ProviderLimits
		rows, err := e.database.Plans([]string{id})
		if err != nil {
			return err
		}
		if len(rows) > 0 {
			previous = rows[0]
		}

		for _, w := range previous.GetWindows() {
			if !seen[w.GetId()] && len(fresh) < app.MaxLimitWindows {
				fresh = append(fresh, w)
			}
		}
		row := &apppb.ProviderLimits{Provider: id, Windows: fresh}
		return e.database.SavePlan(row)
	}
}

func (e *exitEngines) Plans(_ context.Context, ids []string) []*apppb.ProviderLimits {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.database == nil {
		return nil
	}
	rows, err := e.database.Plans(ids)
	if err != nil {
		slog.Error("Exit plan limits not read", "err", err)
	}
	return rows
}
