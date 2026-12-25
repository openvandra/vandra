package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/exit"
	"google.golang.org/protobuf/proto"
)

const exitGrants = "exit-grants"
const maxExitEntries = exit.MaxEntries

// ExitProvider is an explicitly lent endpoint, never an agent credential.
type ExitProvider struct {
	Agent    string
	Provider Provider
}

// ExitHost is the Node's owner-only connection to its isolated Exit process.
type ExitHost interface {
	SetEnabled(context.Context, bool) error
	SyncProviders(context.Context, []ExitProvider) error
	Engines(context.Context, []ExitProvider) (*apppb.Engines, error)
	Offer(context.Context, *apppb.CreateExitOffer, []ExitProvider) ([]byte, error)
	Grants(context.Context) ([]*apppb.ExitGrant, error)
	Revoke(context.Context, []byte) error
	SetExpiry(context.Context, *apppb.SetExitGrantExpiry) error
}

func (a *App) ExitProviders(ctx context.Context) ([]ExitProvider, error) {
	var out []ExitProvider
	list := a.engines(ctx)
	for _, e := range list.Engines {
		if e.Agent != "claude" && e.Agent != "codex" {
			continue
		}
		for _, p := range e.Providers {
			_, resolved, err := a.engine(ctx, e.Agent, p.Id)
			if err != nil {
				return nil, err
			}
			out = append(out, ExitProvider{e.Agent, *resolved})
		}
	}
	if len(out) > maxExitEntries {
		return nil, busy()
	}
	return out, nil
}

func (a *App) refreshExitGrants(ctx context.Context) error {
	if a.ExitHost == nil || a.exitOff.Load() {
		return nil
	}
	rows, err := a.ExitHost.Grants(ctx)
	if err != nil {
		return err
	}
	return a.update(ctx, func(tx state.Tx) error {
		for _, g := range rows {
			if err := putMessage(tx, exitGrants, hexShare([16]byte(g.Id)), g); err != nil {
				return err
			}
		}
		return nil
	})
}

func (a *App) exitHostLoop(ctx context.Context) {
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		if a.ExitHost != nil && !a.exitOff.Load() {
			_ = a.syncExitProviders(ctx)
			_ = a.refreshExitGrants(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (a *App) createExitOffer(ctx context.Context, q *apppb.CreateExitOffer) ([]byte, error) {
	if q.NoExpiry && q.ExpiresMs != 0 {
		return nil, invalid("an offer with no expiry names no end")
	}
	if a.exitOff.Load() || a.ExitHost == nil {
		return nil, exitUnavailable()
	}
	providers, err := a.ExitProviders(ctx)
	if err != nil {
		return nil, err
	}
	code, err := a.ExitHost.Offer(ctx, q, providers)
	if err == nil {
		err = a.refreshExitGrants(ctx)
	}
	return code, err
}

// setExitGrantExpiry has an existing grant end then, or not until revoked.
func (a *App) setExitGrantExpiry(ctx context.Context, q *apppb.SetExitGrantExpiry) error {
	now := time.Now()
	if len(q.Id) != 16 || q.NoExpiry && q.ExpiresMs != 0 || !q.NoExpiry && (q.ExpiresMs <= now.UnixMilli() || q.ExpiresMs > now.Add(exit.MaxGrantLifetime).UnixMilli()) {
		return invalid("choose 1 to 366 days or no expiry")
	}
	if a.exitOff.Load() || a.ExitHost == nil {
		return exitUnavailable()
	}
	if err := a.ExitHost.SetExpiry(ctx, q); err != nil {
		return err
	}
	return a.refreshExitGrants(ctx)
}

func (a *App) hostedExitEngines(ctx context.Context) ([]byte, error) {
	if a.exitOff.Load() || a.ExitHost == nil {
		return nil, exitUnavailable()
	}
	providers, err := a.ExitProviders(ctx)
	if err != nil {
		return nil, err
	}
	engines, err := a.ExitHost.Engines(ctx, providers)
	if err != nil {
		return nil, err
	}
	return proto.Marshal(engines)
}

func (a *App) StartExitHost(ctx context.Context) error {
	return a.ExitHost.SetEnabled(ctx, !a.exitOff.Load())
}

// syncExitProviders also clears stale lending material when resolution fails.
func (a *App) syncExitProviders(ctx context.Context) error {
	if a.ExitHost == nil {
		return nil
	}
	providers, err := a.ExitProviders(ctx)
	if err != nil {
		providers = nil
	}
	err = a.ExitHost.SyncProviders(ctx, providers)
	switch {
	case err != nil && ctx.Err() == nil:
		if !a.exitSyncFailing.Swap(true) {
			slog.Warn("the hosted Exit's providers could not be synced; retrying", "err", err)
		}
	case err == nil && a.exitSyncFailing.Swap(false):
		slog.Info("the hosted Exit's providers are synced again")
	}
	return err
}

func (a *App) exitLendingLoop(ctx context.Context, collection string) {
	sub, err := a.srv.Watch(ctx, collection, nil)
	if err != nil {
		return
	}
	defer func() { _ = sub.Close() }()
	for {
		if _, err := sub.Next(ctx); err != nil {
			return
		}
		_ = a.syncExitProviders(ctx)
	}
}

func (a *App) ExitPolicy(ctx context.Context) []exit.LendingPolicy {
	var accounts []string
	_ = a.eachEntity(ctx, providers, func(b []byte) {
		p := &apppb.Provider{}
		if proto.Unmarshal(b, p) == nil && p.Kind == apppb.ProviderKind_PROVIDER_KIND_ACCOUNT && len(accounts) < maxExitEntries {
			accounts = append(accounts, p.Id)
		}
	})
	rows := make([]exit.LendingPolicy, 0, 2)
	_ = a.update(ctx, func(tx state.Tx) error {
		for _, id := range []string{"claude", "codex"} {
			version, _, err := tx.Get(sharePrivate, homePlanVersion+id)
			if err != nil {
				return err
			}
			p := exit.LendingPolicy{Agent: id, HomeVersion: string(version)}
			if a.agent(id) != nil {
				p.Bridges = mayUse(tx, id, apppb.AgentUse_AGENT_USE_BRIDGE) == nil
				agent, err := loadAgent(tx, id)
				p.HomeAccount = exit.AccountDigest(agent.GetAccount())
				p.Own = p.Bridges && err == nil && agent.GetState() != apppb.AgentState_AGENT_STATE_SIGNED_OUT && mayRunOwn(tx, id, "") == nil
			}
			if p.Own {
				appendPolicyPlan(tx, &p, "home:"+id)
			}
			if p.Bridges && a.claudeAccount(id) {
				for _, account := range accounts {
					appendPolicyPlan(tx, &p, account)
				}
			}
			rows = append(rows, p)
		}
		return nil
	})
	return rows
}

// Read observations in the policy transaction so a replaced account
// cannot contribute its previous plan to the new snapshot.
func appendPolicyPlan(tx state.Tx, p *exit.LendingPolicy, id string) {
	b, ok, err := tx.Get(limits, id)
	row := &apppb.ProviderLimits{}
	if err != nil || !ok || proto.Unmarshal(b, row) != nil || !validLimits(row.Windows) {
		return
	}
	plan := &apppb.ProviderLimits{Provider: id, RefreshFailedAtMs: row.RefreshFailedAtMs, EventAtMs: row.EventAtMs, DroppedAtMs: row.DroppedAtMs}
	for _, w := range row.Windows {
		if w.Agent == p.Agent && (w.ResetsAtMs == 0 || w.ResetsAtMs > time.Now().UnixMilli()) {
			// The owner-only policy and Exit database use native keys until
			// the grant-filtered listing is built.
			plan.Windows = append(plan.Windows, &apppb.LimitWindow{Id: w.Id, Label: "Plan", Group: exit.PlanGroupID(w), Agent: w.Agent, Kind: w.Kind, UsedFraction: w.UsedFraction, Status: w.Status, ResetsAtMs: w.ResetsAtMs, ObservedAtMs: w.ObservedAtMs})
		}
	}
	if len(plan.Windows) > 0 {
		p.Plans = append(p.Plans, plan)
	}
}
