package app

import (
	"cmp"
	"context"
	"slices"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
)

// withDefaults fills in what in leaves out, for c, from the override of
// the project the session starts in, then the Network's setting: its
// agent, then that agent's model and effort. A default this Node cannot
// run is passed over; what none sets is left for the session that starts
// it, or the agent, to give. A copy keeps its original's.
func (a *App) withDefaults(ctx context.Context, c starter, in *startArgs) error {
	if in.From != "" {
		return nil
	}
	// The directory is read before the transaction: see spot.
	cwd := cmp.Or(in.Cwd, c.cwd)
	var sp spot
	var realCheckout string
	if cwd != "" {
		sp = lookAt(cwd)
		realCheckout = realDir(sp.checkout)
	}
	return a.srv.Update(ctx, func(tx state.Tx) error {
		project := ""
		if cwd != "" {
			checkout, _, err := a.placeIn(tx, sp)
			if err != nil {
				return err
			}
			project = sp.real
			if checkout != "" {
				project = realCheckout
			}
		}
		network, err := loadChildDefaults(tx, childDefaults, childDefaultsID)
		if err != nil {
			return err
		}
		override := &apppb.ChildDefaults{}
		if project != "" {
			if override, err = loadChildDefaults(tx, projectDefaults, project); err != nil {
				return err
			}
		}
		layers := []*apppb.ChildDefaults{override, network}
		if in.Agent == "" {
			for _, l := range layers {
				if id := l.GetAgent(); id != "" && a.agent(id) != nil {
					in.Agent = id
					break
				}
			}
		}
		agent := cmp.Or(in.Agent, c.agent)
		if in.Provider == "" && in.Via == nil {
			// A model named alone runs through the default's provider, if
			// that provider runs it.
			for _, l := range layers {
				m := agentDefault(l, agent).GetModel()
				if m == nil || !a.canRun(tx, agent, m.GetProvider(), cmp.Or(in.Model, m.GetModel())) {
					continue
				}
				in.Provider = cmp.Or(m.GetProvider(), ownProvider)
				in.Model = cmp.Or(in.Model, m.GetModel())
				break
			}
		}
		if in.Effort == "" {
			for _, l := range layers {
				if e := agentDefault(l, agent).GetEffort(); e != "" {
					in.Effort, in.fitEffort = e, true
					break
				}
			}
		}
		return nil
	})
}

func agentDefault(d *apppb.ChildDefaults, agent string) *apppb.AgentDefault {
	i := slices.IndexFunc(d.GetAgents(), func(r *apppb.AgentDefault) bool { return r.GetAgent() == agent })
	if i < 0 {
		return nil
	}
	return d.GetAgents()[i]
}

// canRun says whether agent runs model on this Node through provider, its
// own sign-in if empty: a provider that lists its models must list model.
// An agent's own may run a model it does not list, as the user names it,
// if it offers a choice of model at all.
func (a *App) canRun(tx state.Tx, agent, provider, model string) bool {
	if a.agent(agent) == nil {
		return false
	}
	if provider == "" {
		// A model named for an agent that offers no choice of one would
		// fail to start.
		a.mu.Lock()
		offers := len(a.models[agent]) > 0
		a.mu.Unlock()
		if model != "" && !offers {
			return false
		}
		off, err := ownOff(tx, agent)
		if err != nil || off {
			return false
		}
		row, err := loadAgent(tx, agent)
		return err == nil && row.GetState() != apppb.AgentState_AGENT_STATE_SIGNED_OUT
	}
	p, err := loadProvider(tx, provider)
	if err != nil {
		return false
	}
	d, ok := a.dialectFor(agent, p)
	if !ok {
		return false
	}
	if model == "" {
		return true
	}
	// A bridge runs only what its answering Node offers, once that has said.
	if p.GetKind() == apppb.ProviderKind_PROVIDER_KIND_BRIDGE {
		list, known, err := a.providerModels(tx, agent, p, d)
		return err == nil && (!known || slices.ContainsFunc(list, func(m *apppb.Model) bool { return m.GetId() == model }))
	}
	listed := modelsFor(p, d)
	return len(listed) == 0 || slices.Contains(listed, model)
}

// hasEffort says whether agent's model, through provider, offers effort,
// as chooseModel lists them: a provider's own models offer none, and a
// bridge's are its answering Node's.
func (a *App) hasEffort(tx state.Tx, agent, provider, model, effort string) bool {
	var list []*apppb.Model
	if provider == "" {
		a.mu.Lock()
		list = a.models[agent]
		a.mu.Unlock()
	} else {
		p, err := loadProvider(tx, provider)
		if err != nil {
			return false
		}
		d, ok := a.dialectFor(agent, p)
		if !ok {
			return false
		}
		if list, ok, err = a.providerModels(tx, agent, p, d); err != nil || !ok {
			return false
		}
	}
	i := slices.IndexFunc(list, func(m *apppb.Model) bool { return m.GetId() == model })
	return i >= 0 && slices.ContainsFunc(list[i].GetEfforts(), func(e *apppb.Effort) bool { return e.GetId() == effort })
}
