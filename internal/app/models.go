package app

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// Modeled is an Agent that can say which models its sessions can use.
type Modeled interface {
	// Models lists them. One with an empty id stands for the agent's own
	// default. A turn uses its SessionRef's model and effort or fails.
	Models(ctx context.Context) ([]*apppb.Model, error)
}

// Resolver is a Modeled agent whose model ids are aliases, as "opus".
type Resolver interface {
	// Resolve names the model id stood for when last listed, as the
	// prices know it; empty if unknown.
	Resolve(id string) string
}

const (
	maxOffered   = 64 // models an agent offers
	maxEfforts   = 16
	maxModelText = 256
)

func bounded(list []*apppb.Model) []*apppb.Model {
	list = list[:min(len(list), maxOffered)]
	for _, m := range list {
		m.Id, m.Name, m.Description = truncate(m.GetId(), maxModelText), truncate(m.GetName(), maxModelText), truncate(m.GetDescription(), maxModelText)
		m.StandsFor, m.Price = truncate(m.GetStandsFor(), maxModelText), truncate(m.GetPrice(), maxModelText)
		m.Efforts = m.Efforts[:min(len(m.Efforts), maxEfforts)]
		for _, e := range m.Efforts {
			e.Id, e.Name, e.Description = truncate(e.GetId(), maxModelText), truncate(e.GetName(), maxModelText), truncate(e.GetDescription(), maxModelText)
		}
	}
	return list
}

// withFamilies sets each model's family from the prices in use, by the
// model its id stands for.
func (a *App) withFamilies(agent Agent, list []*apppb.Model) []*apppb.Model {
	c := a.prices.Load()
	r, _ := as[Resolver](agent)
	for _, m := range list {
		name := m.GetId()
		if r != nil {
			name = cmp.Or(r.Resolve(name), name)
		}
		m.Family = truncate(c.Family(name), maxModelText)
	}
	return list
}

// chooseModel sets s to use provider, and model at effort among those it
// offers: the provider's models if it names any, else the agent's. Empty
// is the agent's own and always allowed.
func (a *App) chooseModel(tx state.Tx, s *apppb.Session, provider, model, effort string) error {
	a.mu.Lock()
	list := a.models[s.GetAgent()]
	a.mu.Unlock()
	if provider != "" {
		p, err := loadProvider(tx, provider)
		if isNotFound(err) {
			return invalid("no provider " + provider)
		}
		if err != nil {
			return err
		}
		d, ok := a.dialectFor(s.GetAgent(), p)
		if !ok {
			return invalid("agent " + s.GetAgent() + " cannot use provider " + p.GetName())
		}
		if offered := modelsFor(p, d); len(offered) > 0 {
			list = nil
			for _, id := range offered {
				list = append(list, &apppb.Model{Id: id})
			}
		}
		// Through a provider the model is named, never the agent's default:
		// what that is depends on the account answering, which the Node
		// does not know, so a default would show one model and run another.
		// A bridge's is the answering Node's to know, as it lists them.
		if model == "" && p.GetKind() != apppb.ProviderKind_PROVIDER_KIND_BRIDGE {
			if model = namedDefault(list); model == "" {
				return invalid("name a model for provider " + p.GetName())
			}
		}
	}
	if model != "" || effort != "" {
		i := slices.IndexFunc(list, func(m *apppb.Model) bool { return m.GetId() == model })
		switch {
		case i < 0 && len(list) == 0 && provider == "":
			return invalid("agent " + s.GetAgent() + " offers no choice of model")
		case i < 0 && effort != "":
			return invalid("model " + model + " has no effort " + effort)
		case i < 0 && !validModel(model):
			// One not listed is the user's to name, as the agent takes it.
			return invalid("a model id is up to 128 letters, digits and . _ - : / @ [ ]")
		case i >= 0 && effort != "" && !slices.ContainsFunc(list[i].GetEfforts(), func(e *apppb.Effort) bool { return e.GetId() == effort }):
			return invalid("model " + model + " has no effort " + effort)
		}
	}
	s.Provider, s.Model, s.Effort = provider, model, effort
	s.CustomModel = model != "" && !slices.ContainsFunc(list, func(m *apppb.Model) bool { return m.GetId() == model })
	a.recent.note(s.GetAgent(), provider, model, time.Now().UnixMilli())
	return nil
}

// namedDefault is the model list names first: the one the agent's own
// default stands for, else its first named.
func namedDefault(list []*apppb.Model) string {
	var first string
	for _, m := range list {
		if m.GetId() != "" && first == "" {
			first = m.GetId()
		}
	}
	i := slices.IndexFunc(list, func(m *apppb.Model) bool { return m.GetId() == "" && m.GetStandsFor() != "" })
	if i < 0 {
		return first
	}
	if j := slices.IndexFunc(list, func(m *apppb.Model) bool {
		return m.GetId() != "" && m.GetName() == list[i].GetStandsFor()
	}); j >= 0 {
		return list[j].GetId()
	}
	return first
}

func (a *App) setModel(tx state.Tx, m *apppb.SetModel) error {
	s, err := loadSession(tx, m.GetSessionId())
	if err != nil {
		return err
	}
	if a.agent(s.GetAgent()) == nil {
		return &state.Rejection{Code: "unavailable", Message: "agent " + s.GetAgent() + " is not available on this Node"}
	}
	if err := mayRunOwn(tx, s.GetAgent(), m.GetProvider()); err != nil {
		return err
	}
	if err := a.chooseModel(tx, s, m.GetProvider(), m.GetModel(), m.GetEffort()); err != nil {
		return err
	}
	if s.GetLastTurn().GetCode() == "provider_unavailable" || s.GetLastTurn().GetCode() == "model_unavailable" || s.GetLastTurn().GetCode() == "bridge_unavailable" {
		s.LastTurn = nil
	}
	return saveSession(tx, s)
}
