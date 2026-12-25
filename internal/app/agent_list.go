package app

import (
	"context"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const agentListQuery = "agent.list"

// agentLister answers "agent.list": the ids a token's caller starts and
// changes sessions with, and nothing else of the agents or providers.
type agentLister struct{ a *App }

func (q agentLister) Query(ctx context.Context, _ keywire.Peer, _ []byte) ([]byte, error) {
	a := q.a
	offered := a.tokenAgents()
	var providerRows []*apppb.Provider
	if err := a.eachEntity(ctx, providers, func(b []byte) {
		p := &apppb.Provider{}
		if proto.Unmarshal(b, p) == nil {
			providerRows = append(providerRows, p)
		}
	}); err != nil {
		return nil, err
	}
	out := &apppb.ListedAgents{Agents: []*apppb.ListedAgent{}, Providers: []*apppb.ListedProvider{}}
	if err := a.srv.Update(ctx, func(tx state.Tx) error {
		out.Agents, out.Providers = out.Agents[:0], out.Providers[:0]
		for _, o := range offered {
			off, err := ownOff(tx, o.ID)
			if err != nil {
				return err
			}
			a.mu.Lock()
			own := a.models[o.ID]
			a.mu.Unlock()
			out.Agents = append(out.Agents, &apppb.ListedAgent{Id: o.ID, Name: o.Name, Own: !off,
				Permissions: levelsOf(o.Agent), Models: listedModels(own)})
		}
		for _, p := range providerRows {
			// An Exit's runs nothing while this Node takes no Exits.
			if p.GetExitId() != "" && a.exitOff.Load() {
				continue
			}
			lp := &apppb.ListedProvider{Id: p.GetId(), Name: p.GetName()}
			for _, o := range offered {
				d, ok := a.dialectFor(o.ID, p)
				if !ok {
					continue
				}
				models, _, err := a.providerModels(tx, o.ID, p, d)
				if err != nil {
					return err
				}
				lp.Agents = append(lp.Agents, &apppb.ProviderAgent{Agent: o.ID, Models: listedModels(models)})
			}
			if len(lp.Agents) > 0 {
				out.Providers = append(out.Providers, lp)
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return proto.Marshal(out)
}

// listedModels are models as a caller names them; the agent's default,
// which has no id, is named by leaving model out.
func listedModels(models []*apppb.Model) []*apppb.ListedModel {
	var out []*apppb.ListedModel
	for _, m := range models {
		if m.GetId() == "" {
			continue
		}
		l := &apppb.ListedModel{Id: m.GetId(), Name: m.GetName(), DefaultEffort: m.GetDefaultEffort()}
		for _, e := range m.GetEfforts() {
			l.Efforts = append(l.Efforts, e.GetId())
		}
		out = append(out, l)
	}
	return out
}

func (a *App) tokenAgents() []Offered {
	var offered []Offered
	for _, o := range a.offeredNow() {
		// A token starts no native terminal, nor an agent new work is not
		// given to.
		if _, terminalOnly := as[TerminalAgent](o.Agent); terminalOnly || antigravityOff(o.ID, a.antigravityACP.Load()) {
			continue
		}
		offered = append(offered, o)
	}
	return offered
}
