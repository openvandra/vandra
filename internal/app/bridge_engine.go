package app

import (
	"context"
	"errors"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// engineWith is p as agent answers bridges with it: never a bridge itself,
// so that bridges do not lead on from Node to Node, and only a provider
// the agent can use.
func (a *App) engineWith(agent string, p *apppb.Provider) (*Provider, error) {
	if p.GetKind() == apppb.ProviderKind_PROVIDER_KIND_BRIDGE {
		return nil, errors.New("a bridge does not answer another")
	}
	d, ok := a.dialectFor(agent, p)
	if !ok {
		return nil, errors.New(agent + " cannot use " + p.GetName())
	}
	return a.reached(p, d)
}

// engine resolves what answers a bridge here: agent, which must answer
// bridges, with this Node's provider id, nil for its own sign-in.
func (a *App) engine(ctx context.Context, agent, id string) (Engine, *Provider, error) {
	e, ok := as[Engine](a.agent(agent))
	if !ok {
		return nil, nil, &state.Rejection{Code: "refused", Message: "no agent " + agent + " answers bridges on this Node"}
	}
	if err := a.srv.Update(ctx, func(tx state.Tx) error {
		return mayUse(tx, agent, apppb.AgentUse_AGENT_USE_BRIDGE)
	}); err != nil {
		return nil, nil, err
	}
	if id == "" {
		return e, nil, nil
	}
	var p *Provider
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		stored, err := loadProvider(tx, id)
		if isNotFound(err) {
			return &state.Rejection{Code: "refused", Message: "the provider is gone"}
		}
		if err != nil {
			return err
		}
		if p, err = a.engineWith(agent, stored); err != nil {
			return &state.Rejection{Code: "refused", Message: err.Error()}
		}
		return a.giveKey(p, stored)
	})
	return e, p, err
}
