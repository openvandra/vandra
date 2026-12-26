package app

import (
	"context"
	"maps"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
	"github.com/openvandra/vandra/internal/exit"
	"google.golang.org/protobuf/proto"
)

func (b exitAdapter) Resolve(ctx context.Context, agent, id string) (*bridge.Provider, error) {
	var p *Provider
	err := b.a.update(ctx, func(tx state.Tx) error {
		stored, err := loadProvider(tx, id)
		if isNotFound(err) {
			return &state.Rejection{Code: "refused", Message: "the provider is gone"}
		}
		if err != nil {
			return err
		}
		if p, err = b.a.engineWith(agent, stored); err != nil {
			return &state.Rejection{Code: "refused", Message: err.Error()}
		}
		return nil
	})
	return p, err
}
func (b exitAdapter) With(agent string, p *apppb.Provider) (*bridge.Provider, error) {
	return b.a.engineWith(agent, p)
}
func (b exitAdapter) Stored(ctx context.Context) []*apppb.Provider {
	var out []*apppb.Provider
	_ = b.a.eachEntity(ctx, providers, func(data []byte) {
		p := &apppb.Provider{}
		if proto.Unmarshal(data, p) == nil && !isLocalAgentAccount(p.GetKind()) {
			out = append(out, p)
		}
	})
	return out
}
func (b exitAdapter) Models(ctx context.Context) map[string][]*apppb.Model {
	models := make(map[string][]*apppb.Model)
	err := b.a.update(ctx, func(tx state.Tx) error {
		b.a.mu.Lock()
		source := maps.Clone(b.a.models)
		providers := maps.Clone(b.a.ownProviders)
		b.a.mu.Unlock()
		for agent, list := range source {
			hidden, err := hiddenOwnProviders(tx, agent)
			if err != nil {
				return err
			}
			models[agent] = visibleOwnModels(list, providers[agent], hidden)
		}
		return nil
	})
	if err != nil {
		return nil
	}
	return models
}
func (b exitAdapter) Offered() []exit.Offered {
	var out []exit.Offered
	for _, o := range b.a.offeredNow() {
		global := false
		if instructions, ok := as[BridgeInstructions](o.Agent); ok {
			global = instructions.BridgeGlobalInstructions()
		}
		out = append(out, exit.Offered{ID: o.ID, Name: o.Name, GlobalInstructions: global})
	}
	return out
}
func (b exitAdapter) BridgeLimits(agent string, p *bridge.Provider) func(context.Context, []*apppb.LimitWindow) error {
	return b.a.bridgeLimits(agent, p)
}
func (b exitAdapter) Plans(ctx context.Context, ids []string) []*apppb.ProviderLimits {
	var out []*apppb.ProviderLimits
	_ = b.a.update(ctx, func(tx state.Tx) error {
		for _, id := range ids {
			row := &apppb.ProviderLimits{}
			data, ok, err := tx.Get(limits, id)
			if err != nil {
				return err
			}
			if ok && proto.Unmarshal(data, row) == nil {
				out = append(out, row)
			}
		}
		return nil
	})
	return out
}
func (b exitAdapter) AnswersBridges(ctx context.Context, agent string) (bool, bool) {
	return b.a.answersBridges(ctx, agent)
}

// answersBridges says whether agent's restrictions allow bridged turns,
// and whether its own sign-in can answer them: not while it is signed out
// or its own configuration is off.
func (a *App) answersBridges(ctx context.Context, agent string) (allowed, own bool) {
	_ = a.update(ctx, func(tx state.Tx) error {
		if mayUse(tx, agent, apppb.AgentUse_AGENT_USE_BRIDGE) != nil {
			return nil
		}
		allowed = true
		off, err := ownOff(tx, agent)
		if err != nil || off {
			return err
		}
		row, err := loadAgent(tx, agent)
		own = err == nil && row.GetState() != apppb.AgentState_AGENT_STATE_SIGNED_OUT
		return nil
	})
	return allowed, own
}
