package app

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/prices"
	"github.com/openvandra/vandra/internal/apppb"
)

// Modeled is an Agent that can say which models its sessions can use.
type Modeled interface {
	// Models lists them. One with an empty id stands for the agent's own
	// default. A turn uses its SessionRef's model and effort or fails.
	Models(ctx context.Context) ([]*apppb.Model, error)
}

// ModelCataloger is a Modeled agent that declares structured associations
// between its own providers and their model ids.
type ModelCataloger interface {
	Modeled
	ModelCatalog(ctx context.Context) (*apppb.PluginModels, error)
}

const (
	// MaxOfferedModels bounds the models an agent offers: one that runs on its own
	// configuration offers its every provider's, which run past a few dozen.
	MaxOfferedModels = 256
	maxEfforts       = 16
	// MaxOfferedModelID is the byte limit for a model selection sent back to an agent.
	MaxOfferedModelID = 256
	maxModelText      = MaxOfferedModelID
	maxOwnProviders   = 256
)

func bounded(list []*apppb.Model) []*apppb.Model {
	list = list[:min(len(list), MaxOfferedModels)]
	for _, m := range list {
		m.Id, m.Name, m.Description = truncate(m.GetId(), MaxOfferedModelID), truncate(m.GetName(), maxModelText), truncate(m.GetDescription(), maxModelText)
		m.StandsFor, m.Price = truncate(m.GetStandsFor(), maxModelText), truncate(m.GetPrice(), maxModelText)
		m.Resolved = truncate(m.GetResolved(), maxModelText)
		m.Efforts = m.Efforts[:min(len(m.Efforts), maxEfforts)]
		for _, e := range m.Efforts {
			e.Id, e.Name, e.Description = truncate(e.GetId(), maxModelText), truncate(e.GetName(), maxModelText), truncate(e.GetDescription(), maxModelText)
		}
	}
	return list
}

// boundedOwnProviders keeps associations only for models that survived the
// model bounds. Provider ids remain intact and overlong ids are unsupported.
func boundedOwnProviders(list []*apppb.AgentOwnProvider, models []*apppb.Model) []*apppb.AgentOwnProvider {
	known := make(map[string]bool, len(models))
	for _, model := range models {
		known[model.GetId()] = true
	}
	seen := make(map[string]bool)
	out := make([]*apppb.AgentOwnProvider, 0, min(len(list), maxOwnProviders))
	for _, provider := range list {
		id := provider.GetId()
		if id == "" || len(id) > maxModelText || seen[id] || len(out) >= maxOwnProviders {
			continue
		}
		seen[id] = true
		ids := make([]string, 0, min(len(provider.GetModels()), MaxOfferedModels))
		modelSeen := map[string]bool{}
		for _, model := range provider.GetModels() {
			model = truncate(model, MaxOfferedModelID)
			if known[model] && !modelSeen[model] && len(ids) < MaxOfferedModels {
				ids = append(ids, model)
				modelSeen[model] = true
			}
		}
		if len(ids) == 0 {
			continue
		}
		out = append(out, &apppb.AgentOwnProvider{Id: id, Name: truncate(cmp.Or(provider.GetName(), id), maxModelText), Models: ids})
	}
	return out
}

// withFamilies sets each model's family and catalog price (when not already
// stated by the agent) from the prices in use, by the model it runs as; the
// agent's default's by the model it stands for.
func (a *App) withFamilies(list []*apppb.Model) []*apppb.Model {
	c := a.prices.Load()
	now := time.Now()
	for _, m := range list {
		name := cmp.Or(m.GetResolved(), m.GetId())
		if name == "" && m.GetStandsFor() != "" {
			if i := slices.IndexFunc(list, func(o *apppb.Model) bool { return o.GetId() != "" && o.GetName() == m.GetStandsFor() }); i >= 0 {
				name = cmp.Or(list[i].GetResolved(), list[i].GetId())
			}
		}
		m.Family = truncate(c.Family(name), maxModelText)
		if m.GetPrice() == "" && name != "" {
			if price := modelPriceSummary(c, name, now); price != "" {
				m.Price = truncate(price, maxModelText)
			}
		}
	}
	return list
}

func modelPriceSummary(c *prices.Prices, name string, at time.Time) string {
	pm, ok := c.Lookup("", name)
	if !ok {
		return ""
	}
	tiers, ok := pm.PriceTiers(at)
	if !ok || len(tiers) == 0 {
		return ""
	}
	base := tiers[0]
	summary := fmt.Sprintf("$%g/$%g per Mtok", base.InputUSD, base.OutputUSD)
	if base.InputUSD == 0 && base.OutputUSD == 0 {
		summary = "Free"
	}
	if len(tiers) == 1 {
		return summary
	}
	extra := make([]string, 0, len(tiers)-1)
	for _, t := range tiers[1:] {
		extra = append(extra, fmt.Sprintf("$%g/$%g over %s", t.InputUSD, t.OutputUSD, formatTokenThreshold(t.Above)))
	}
	return summary + " (" + strings.Join(extra, ", ") + ")"
}

func formatTokenThreshold(n int64) string {
	switch {
	case n >= 1_000_000 && n%1_000_000 == 0:
		return fmt.Sprintf("%dM", n/1_000_000)
	case n >= 1_000 && n%1_000 == 0:
		return fmt.Sprintf("%dk", n/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}

// chooseModel sets s to use provider, and model at effort among those it
// offers: the provider's models if it names any, else the agent's. Empty
// is the agent's own and always allowed.
func (a *App) chooseModel(tx state.Tx, s *apppb.Session, provider, model, effort string) error {
	return a.chooseModelWith(tx, s, provider, model, effort, false, false, effort != "")
}

func (a *App) chooseModelWith(tx state.Tx, s *apppb.Session, provider, model, effort string, dropIncompatibleModel, dropIncompatibleEffort, explicitEffort bool) error {
	a.mu.Lock()
	list := a.models[s.GetAgent()]
	a.mu.Unlock()
	known := true
	isBridge := false
	isAgentAccount := false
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
		offered, pKnown, err := a.providerModels(tx, s.GetAgent(), p, d)
		if err != nil {
			return err
		}
		list = offered
		// Through a provider the model is named, never the agent's default:
		// what that is depends on the account answering, which the Node
		// does not know, so a default would show one model and run another.
		// A bridge's is the answering Node's to know, as it lists them; a
		// local agent account allows empty (its own default) just like the
		// agent's default login.
		switch {
		case p.GetKind() == apppb.ProviderKind_PROVIDER_KIND_BRIDGE:
			isBridge = true
			known = pKnown
			list = nil
			// Only what the answering Node offers, once it has said: a bridge runs no
			// model it does not list.
			if known {
				if dropIncompatibleModel && model != "" && !slices.ContainsFunc(offered, func(m *apppb.Model) bool { return m.GetId() == model }) {
					model = ""
				}
				if model == "" && p.GetExitId() != "" {
					model = namedDefault(offered)
				}
				if model != "" && !slices.ContainsFunc(offered, func(m *apppb.Model) bool { return m.GetId() == model }) {
					return invalid("the bridge does not offer model " + model)
				}
				list = offered
			} else {
				if dropIncompatibleModel {
					model = ""
				}
				if dropIncompatibleEffort {
					effort = ""
				}
			}
		case isLocalAgentAccount(p.GetKind()):
			isAgentAccount = true
			if dropIncompatibleModel && model != "" && !slices.ContainsFunc(list, func(m *apppb.Model) bool { return m.GetId() == model }) {
				model = ""
			}
		default:
			if dropIncompatibleModel && model != "" && !slices.ContainsFunc(list, func(m *apppb.Model) bool { return m.GetId() == model }) {
				model = ""
			}
			if model == "" {
				if model = namedDefault(list); model == "" {
					return invalid("name a model for provider " + p.GetName())
				}
			}
		}
	} else if dropIncompatibleModel && model != "" && !slices.ContainsFunc(list, func(m *apppb.Model) bool { return m.GetId() == model }) {
		model = ""
	}
	if dropIncompatibleEffort && effort != "" && known {
		i := slices.IndexFunc(list, func(m *apppb.Model) bool { return m.GetId() == model })
		if i < 0 || !slices.ContainsFunc(list[i].GetEfforts(), func(e *apppb.Effort) bool { return e.GetId() == effort }) {
			effort = ""
		}
	}
	// Changing only effort does not make a saved choice a hand-typed ID,
	// even while the first catalog is still missing.
	learns := false
	if provider == "" || isAgentAccount {
		gen := a.gens.currentOf(s.GetAgent())
		learns = gen != nil && gen.sessionModels != nil
	}
	keepChoice := learns && s.GetModel() == model && s.GetProvider() == provider
	if isBridge && !known {
		if effort != "" && explicitEffort {
			return invalid("the bridge models are not known; cannot validate effort")
		}
		if model != "" && !validModel(model) {
			return invalid("a model id is up to 128 letters, digits and . _ - : / @ [ ]")
		}
	} else if model != "" || effort != "" {
		i := slices.IndexFunc(list, func(m *apppb.Model) bool { return m.GetId() == model })
		// An agent with its own provider catalog can take a typed id
		// while its first list is still being discovered.
		if len(list) == 0 && provider == "" && !keepChoice {
			if _, ok := as[ModelCataloger](a.agent(s.GetAgent())); !ok {
				return invalid("agent " + s.GetAgent() + " offers no choice of model")
			}
		}
		switch {
		case i < 0 && effort != "" && learns && !hasNamedModels(list):
			return invalid("refresh the model list before choosing an effort for an unknown model")
		case i < 0 && effort != "":
			return invalid("model " + model + " has no effort " + effort)
		case i < 0 && !keepChoice && !validModel(model):
			// One not listed is the user's to name, as the agent takes it.
			return invalid("a model id is up to 128 letters, digits and . _ - : / @ [ ]")
		case i >= 0 && effort != "" && !slices.ContainsFunc(list[i].GetEfforts(), func(e *apppb.Effort) bool { return e.GetId() == effort }):
			return invalid("model " + model + " has no effort " + effort)
		}
	}
	if s.Provider != provider || s.Model != model {
		s.CompactWindow = 0
	}
	// Keep a deliberate reset across retries, but never carry it to a
	// different model or login. An unchanged empty effort is not a reset.
	s.ResetEffort = keepChoice && effort == "" && (s.GetResetEffort() || s.GetEffort() != "")
	s.Provider, s.Model, s.Effort = provider, model, effort
	// Reselecting a now-listed ID makes it subject to later removals.
	listed := slices.ContainsFunc(list, func(m *apppb.Model) bool { return m.GetId() == model })
	if !keepChoice || listed {
		s.CustomModel = known && model != "" && !listed
	}
	if !isAgentAccount {
		a.recent.note(s.GetAgent(), provider, model, time.Now().UnixMilli())
	}
	return nil
}

// providerModels are the models agent offers through p, reached through
// dialect d: those p offers, else the agent's own; a bridge's, those the
// answering Node offers, known once it has said; a local agent account's,
// strictly its own discovered models (never borrowed from the default login).
func (a *App) providerModels(tx state.Tx, agent string, p *apppb.Provider, d string) ([]*apppb.Model, bool, error) {
	if isLocalAgentAccount(p.GetKind()) {
		return p.GetAccountModels(), true, nil
	}
	if p.GetKind() == apppb.ProviderKind_PROVIDER_KIND_BRIDGE {
		if p.GetExitId() != "" {
			return exitOffered(tx, p)
		}
		return bridgeOffered(tx, p)
	}
	offered := modelsFor(p, d)
	if len(offered) > 0 || isRestrictedModelMode(p.GetModelMode()) {
		var list []*apppb.Model
		for _, id := range offered {
			list = append(list, &apppb.Model{Id: id})
		}
		return list, true, nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.models[agent], true, nil
}

// An empty list or a placeholder for the agent's default says nothing
// about which named models a session can still use.
func hasNamedModels(list []*apppb.Model) bool {
	return slices.ContainsFunc(list, func(m *apppb.Model) bool { return m.GetId() != "" })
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
