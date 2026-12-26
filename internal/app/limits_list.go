package app

import (
	"context"
	"slices"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/exit"
	"google.golang.org/protobuf/proto"
)

const limitsListQuery = "limits.list"

type limitsLister struct{ a *App }

func (q limitsLister) Query(ctx context.Context, _ keywire.Peer, _ []byte) ([]byte, error) {
	a := q.a
	offered := a.tokenAgents()
	var ids []string
	if err := a.eachEntity(ctx, providers, func(b []byte) {
		p := &apppb.Provider{}
		if proto.Unmarshal(b, p) == nil && (p.ExitId != "" || p.Kind == apppb.ProviderKind_PROVIDER_KIND_ACCOUNT || isLocalAgentAccount(p.GetKind())) {
			ids = append(ids, p.Id)
		}
	}); err != nil {
		return nil, err
	}
	out := &apppb.ListedLimits{}
	err := a.update(ctx, func(tx state.Tx) error {
		now := time.Now()
		out.Providers = nil
		for _, o := range offered {
			off, err := ownOff(tx, o.ID)
			if err != nil {
				return err
			}
			agent, err := loadAgent(tx, o.ID)
			if err != nil {
				return err
			}
			if off || agent.GetState() == apppb.AgentState_AGENT_STATE_SIGNED_OUT {
				continue
			}
			plan, err := localPlan(tx, "home:"+o.ID, o.Name, now)
			if err != nil {
				return err
			}
			// An agent that reported events whose windows were all dropped
			// is listed, so that it shows.
			if len(plan.Windows) > 0 || plan.EventAtMs != nil {
				out.Providers = append(out.Providers, plan)
			}
		}
		for _, id := range ids {
			p, err := loadProvider(tx, id)
			if isNotFound(err) {
				continue
			}
			if err != nil {
				return err
			}
			if !slices.ContainsFunc(offered, func(o Offered) bool { _, ok := a.dialectFor(o.ID, p); return ok }) {
				continue
			}
			var plan *apppb.ListedPlan
			switch {
			case p.ExitId != "":
				if a.exitOff.Load() {
					continue
				}
				plan, err = a.exitPlan(tx, p, now)
			case p.Kind == apppb.ProviderKind_PROVIDER_KIND_ACCOUNT:
				plan, err = localPlan(tx, id, p.Name, now)
			case isLocalAgentAccount(p.GetKind()):
				if p.GetState() == apppb.AgentState_AGENT_STATE_SIGNED_OUT {
					continue
				}
				plan, err = localPlan(tx, id, p.Name, now)
			}
			if err != nil {
				return err
			}
			if plan != nil {
				out.Providers = append(out.Providers, plan)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return proto.Marshal(out)
}

func localPlan(tx state.Tx, id, name string, now time.Time) (*apppb.ListedPlan, error) {
	plan := &apppb.ListedPlan{Id: id, Name: name, LoginStatus: planLogin(tx, id, now), Availability: apppb.ListedPlan_unknown}
	b, ok, err := tx.Get(limits, id)
	if err != nil || !ok {
		return plan, err
	}
	row := &apppb.ProviderLimits{}
	if err := proto.Unmarshal(b, row); err != nil {
		return nil, err
	}
	noteCollectionFailure(plan, row, now)
	noteEvents(plan, row, now)
	for _, w := range row.Windows {
		addListedWindow(plan, w, now)
	}
	return plan, nil
}

func (a *App) exitPlan(tx state.Tx, p *apppb.Provider, now time.Time) (*apppb.ListedPlan, error) {
	e, err := findExit(tx, p.ExitId)
	if err != nil || e == nil || e.Removed {
		return nil, err
	}
	if !slices.ContainsFunc(e.Providers, func(ep *apppb.ExitProvider) bool {
		return ep.Id == p.Id && ep.Agent == p.Engine && ep.Provider == p.EngineProvider
	}) {
		return nil, nil
	}
	if _, err := keywire.VerifyToken(e.Share, keywire.NetworkID(e.Host.Network), now, Domain); err != nil {
		return nil, nil
	}
	usage, err := loadExitUsage(tx, e.Id)
	if err != nil || usage.Reachability == "revoked" || usage.Reachability == "expired" {
		return nil, err
	}
	rec, err := loadExitOffer(tx, e.Id)
	if err != nil {
		return nil, err
	}
	plan := &apppb.ListedPlan{Id: p.Id, Name: p.Name, IsExit: true, LoginStatus: apppb.PlanLogin_unknown, Availability: apppb.ListedPlan_unknown}
	engines := rec.GetEngines()
	entry := a.exitEntry(e.Id)
	fetched := time.UnixMilli(rec.GetFetchedMs())
	switch {
	case !entry.invalid.IsZero() && !fetched.After(entry.invalid):
		if !entry.failed.IsZero() && !fetched.After(entry.failed) {
			plan.LastRefreshError = proto.String("exit_unreachable")
			plan.LastAttemptAtMs = proto.Int64(entry.failed.UnixMilli())
		}
		plan.Availability = apppb.ListedPlan_offline
	case engines == nil:
	case now.Sub(fetched) >= exitDiscoveryTTL:
		plan.Availability = apppb.ListedPlan_offline
	case !engines.ReportsLimits && len(engines.Limits) == 0:
		plan.Availability = apppb.ListedPlan_unsupported
	default:
		key := p.EngineProvider
		if key == "" {
			key = "home:" + p.Engine
		}
		for _, row := range engines.Limits {
			if row.Provider != key {
				continue
			}
			if p.EngineProvider == "" {
				noteCollectionFailure(plan, row, now)
			}
			noteEvents(plan, row, now)
			for _, w := range row.Windows {
				if w.Agent == p.Engine {
					addListedWindow(plan, exit.PlanWindow(w), now)
				}
			}
		}
	}
	return plan, nil
}

func addListedWindow(plan *apppb.ListedPlan, w *apppb.LimitWindow, now time.Time) {
	freshness := apppb.ListedWindow_fresh
	if w.ObservedAtMs <= 0 || w.ObservedAtMs > now.Add(MaxLimitClockSkew).UnixMilli() || w.ObservedAtMs < now.Add(-time.Hour).UnixMilli() || w.ResetsAtMs != 0 && w.ResetsAtMs <= now.UnixMilli() {
		freshness = apppb.ListedWindow_stale
	}
	plan.Availability = apppb.ListedPlan_available
	plan.Windows = append(plan.Windows, &apppb.ListedWindow{Id: w.Id, Group: w.Group, GroupId: exit.PlanGroupID(w), Kind: w.Kind, Label: w.Label, UsedFraction: w.UsedFraction, ResetsAtMs: w.ResetsAtMs, Status: w.Status, ObservedAtMs: w.ObservedAtMs, Freshness: freshness})
}

func noteCollectionFailure(plan *apppb.ListedPlan, row *apppb.ProviderLimits, now time.Time) {
	if ms := row.RefreshFailedAtMs; ms > 0 && ms <= now.Add(MaxLimitClockSkew).UnixMilli() {
		plan.LastRefreshError = proto.String("collection_failed")
		plan.LastAttemptAtMs = proto.Int64(ms)
	}
}

// noteEvents says when the plan's agent last reported an event, and last
// reported one with windows that could not be kept. An Exit's clock may
// run ahead; a time past the allowed skew is left out.
func noteEvents(plan *apppb.ListedPlan, row *apppb.ProviderLimits, now time.Time) {
	latest := now.Add(MaxLimitClockSkew).UnixMilli()
	if ms := row.EventAtMs; ms > 0 && ms <= latest {
		plan.EventAtMs = proto.Int64(ms)
	}
	if ms := row.DroppedAtMs; ms > 0 && ms <= latest {
		plan.DroppedAtMs = proto.Int64(ms)
	}
}
