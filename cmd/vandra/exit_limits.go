package main

import (
	"cmp"
	"context"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
	"github.com/openvandra/vandra/internal/exit"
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
	e.mu.Lock()
	account := e.states[agent].account
	source := e.providerSources[id]
	if p == nil {
		source = e.homeSources[id]
	}
	e.mu.Unlock()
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
		if p != nil && (source == "" || e.providerSources[id] != source) {
			return nil
		}
		if p == nil && (account == "" || e.states[agent].account != account) {
			return nil
		}
		if p == nil && e.nodeHosted && (!e.policy[agent].Own || e.homeSources[id] != source || e.policy[agent].HomeAccount != account) {
			return nil
		}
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
		slog.Error("Exit plan limits not read")
	}
	// An unidentified sign-in can lend turns but cannot claim old windows.
	// On a hosted Exit both account probes must also agree.
	rows = slices.DeleteFunc(rows, func(row *apppb.ProviderLimits) bool {
		agent, home := strings.CutPrefix(row.Provider, "home:")
		if !home {
			return false
		}
		if e.nodeHosted {
			return !e.sameHome(agent)
		}
		s, known := e.states[agent]
		return known && (s.Own || agent == "claude") && s.account == ""
	})
	// A clock far ahead must not win a duplicate or crowd valid windows
	// out of the bounded result. A lone future window is still listed as stale.
	latest := time.Now().Add(app.MaxLimitClockSkew).UnixMilli()
	rank := func(w *apppb.LimitWindow) int64 {
		if w.ObservedAtMs > latest {
			return -1
		}
		return w.ObservedAtMs
	}
	// Keep the host snapshot separate from the Exit database. A change
	// of lending policy replaces it, including when a plan disappears.
	for _, policy := range e.policy {
		for _, plan := range policy.Plans {
			if !slices.Contains(ids, plan.Provider) || e.nodeHosted && plan.Provider == "home:"+policy.Agent && !e.sameHome(policy.Agent) {
				continue
			}
			i := slices.IndexFunc(rows, func(r *apppb.ProviderLimits) bool { return r.Provider == plan.Provider })
			if i < 0 {
				i = len(rows)
				rows = append(rows, &apppb.ProviderLimits{Provider: plan.Provider})
			}
			row := rows[i]
			for _, w := range plan.Windows {
				j := slices.IndexFunc(row.Windows, func(old *apppb.LimitWindow) bool { return old.Id == w.Id })
				if j < 0 {
					row.Windows = append(row.Windows, w)
				} else if rank(row.Windows[j]) < rank(w) {
					row.Windows[j] = w
				}
			}
			slices.SortStableFunc(row.Windows, func(a, b *apppb.LimitWindow) int { return cmp.Compare(rank(b), rank(a)) })
			row.Windows = row.Windows[:min(len(row.Windows), app.MaxLimitWindows)]
			if plan.RefreshFailedAtMs <= latest && plan.RefreshFailedAtMs >= rank(row.Windows[0]) {
				row.RefreshFailedAtMs = plan.RefreshFailedAtMs
			}
		}
	}
	return rows
}

func (e *exitEngines) sameHome(agent string) bool {
	p := e.policy[agent]
	return p.Own && p.HomeAccount != "" && p.HomeAccount == e.states[agent].account
}

func validPolicyPlans(p exit.LendingPolicy) bool {
	if len(p.Plans) > exit.MaxEntries+1 {
		return false
	}
	for _, row := range p.Plans {
		if !p.Bridges || len(row.GetWindows()) == 0 || len(row.Windows) > app.MaxLimitWindows {
			return false
		}
		if row.Provider == "home:"+p.Agent {
			if !p.Own {
				return false
			}
		} else if !exit.ValidProviderID(row.Provider) {
			return false
		}
		for _, w := range row.Windows {
			if !app.ValidLimitWindow(w) || w.Agent != p.Agent || w.ObservedAtMs < 0 {
				return false
			}
		}
	}
	return true
}
