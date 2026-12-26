package exit

import (
	"context"
	"slices"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

// lentLimits are the current plan windows of what out lends: each lent
// agent's own sign-in, and each lent account provider with only the lent
// agents' windows. Nothing else of this Node's plans leaves it.
func (h Server) lentLimits(ctx context.Context, out *apppb.Engines) []*apppb.ProviderLimits {
	agents := map[string][]string{}
	var ids []string
	lend := func(id, agent string) {
		if _, ok := agents[id]; !ok {
			ids = append(ids, id)
		}
		if !slices.Contains(agents[id], agent) {
			agents[id] = append(agents[id], agent)
		}
	}
	for _, e := range out.Engines {
		if e.Own {
			lend("home:"+e.Agent, e.Agent)
		}
		for _, p := range e.Providers {
			if p.Kind == apppb.ProviderKind_PROVIDER_KIND_ACCOUNT {
				lend(p.Id, e.Agent)
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	now := time.Now().UnixMilli()
	var lent []*apppb.ProviderLimits
	for _, row := range h.Limits.Plans(ctx, ids) {
		kept := &apppb.ProviderLimits{Provider: row.GetProvider(), EventAtMs: row.GetEventAtMs(), DroppedAtMs: row.GetDroppedAtMs()}
		for _, w := range row.GetWindows() {
			if slices.Contains(agents[row.GetProvider()], w.GetAgent()) && (w.GetResetsAtMs() == 0 || w.GetResetsAtMs() > now) {
				kept.Windows = append(kept.Windows, PlanWindow(w))
			}
		}
		if len(kept.Windows) > 0 {
			if kept.Provider == "home:"+kept.Windows[0].Agent {
				kept.RefreshFailedAtMs = row.RefreshFailedAtMs
			}
			lent = append(lent, kept)
		}
	}
	return lent
}
