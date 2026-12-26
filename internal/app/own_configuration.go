package app

import (
	"slices"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	// ownsOff holds, by agent id, the agents whose own configuration the
	// user turned off: kept, as the agents' rows are rebuilt when the Node
	// starts.
	ownsOff = "own-off"
	// ownHidden holds, by agent id, the names of the agent's own providers
	// the user hid from the model picker.
	ownHidden = "own-hidden"
	// maxHiddenOwnProviders bounds the names kept for one agent.
	maxHiddenOwnProviders = 256
)

// ownOffText says a session asked for its agent's own configuration, which
// the user turned off.
func ownOffText(agent string) string {
	return "the own configuration of agent " + agent + " is off: choose a provider"
}

func (a *App) setAgentOwn(tx state.Tx, m *apppb.SetAgentOwn) error {
	if m.Off == nil && m.Provider == nil {
		return invalid("set off or provider")
	}
	if m.Off != nil {
		if err := a.setOwnConfiguration(tx, m.GetAgent(), m.GetOff()); err != nil {
			return err
		}
	}
	if m.Provider != nil {
		if err := a.setOwnProviderShown(tx, m.GetAgent(), m.GetProvider(), m.GetShow()); err != nil {
			return err
		}
	}
	return nil
}

func (a *App) setOwnConfiguration(tx state.Tx, id string, off bool) error {
	if a.agent(id) == nil {
		return &state.Rejection{Code: "unavailable", Message: "no agent " + id + " on this Node"}
	}
	if off && len(a.dialects(id)) == 0 && !a.claudeAccount(id) && !a.supportsAgentAccounts(id) {
		return invalid("agent " + id + " can use no provider: its own configuration stays on")
	}
	var err error
	if off {
		err = tx.Put(ownsOff, id, []byte{1})
	} else {
		err = tx.Delete(ownsOff, id)
	}
	if err != nil {
		return err
	}
	agent, err := loadAgent(tx, id)
	if err != nil || agent.GetOwnOff() == off {
		return err
	}
	agent.OwnOff = off
	return putAgent(tx, id, agent)
}

// setOwnProviderShown hides one of an agent's own providers from the
// model picker, or shows it again. The agent can still run it.
func (a *App) setOwnProviderShown(tx state.Tx, id, provider string, show bool) error {
	if a.agent(id) == nil {
		return &state.Rejection{Code: "unavailable", Message: "no agent " + id + " on this Node"}
	}
	if provider == "" {
		return invalid("no provider named")
	}
	row, err := loadAgent(tx, id)
	if err != nil {
		return err
	}
	if !row.GetOwnProvidersSupported() || !slices.ContainsFunc(row.GetOwnProviders(), func(p *apppb.AgentOwnProvider) bool {
		return p.GetId() == provider
	}) {
		return invalid("agent does not declare own provider " + provider)
	}
	hidden, err := hiddenOwnProviders(tx, id)
	if err != nil {
		return err
	}
	if show {
		delete(hidden, provider)
	} else if len(hidden) >= maxHiddenOwnProviders {
		return invalid("too many own providers hidden for agent " + id)
	} else {
		hidden[provider] = true
	}
	ids := sortedKeys(hidden)
	if len(ids) == 0 {
		err = tx.Delete(ownHidden, id)
	} else {
		var b []byte
		b, err = proto.Marshal(&apppb.ModelIds{Ids: ids})
		if err == nil {
			err = tx.Put(ownHidden, id, b)
		}
	}
	if err != nil {
		return err
	}
	agent, err := loadAgent(tx, id)
	if err != nil {
		return err
	}
	a.mu.Lock()
	source := append([]*apppb.Model(nil), a.models[id]...)
	a.mu.Unlock()
	agent.OwnHiddenProviders = ids
	agent.Models = visibleOwnModels(source, row.GetOwnProviders(), hidden)
	return putAgent(tx, id, agent)
}

// hiddenOwnProviders are the names of the agent's own providers the user
// hid from the picker.
func hiddenOwnProviders(tx state.Tx, agent string) (map[string]bool, error) {
	b, _, err := tx.Get(ownHidden, agent)
	if err != nil || len(b) == 0 {
		return map[string]bool{}, err
	}
	var ids apppb.ModelIds
	if err := proto.Unmarshal(b, &ids); err != nil {
		return nil, err
	}
	hidden := make(map[string]bool, len(ids.GetIds()))
	for _, name := range ids.GetIds() {
		if name != "" && len(hidden) < maxHiddenOwnProviders {
			hidden[name] = true
		}
	}
	return hidden, nil
}

// sortedKeys names a set of providers in a stable order.
func sortedKeys(set map[string]bool) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// visibleOwnModels leaves out the models of hidden own providers. Their
// ids name the provider before the model, as "magpie/one".
func visibleOwnModels(list []*apppb.Model, providers []*apppb.AgentOwnProvider, hidden map[string]bool) []*apppb.Model {
	if len(hidden) == 0 {
		return list
	}
	hiddenModels := map[string]bool{}
	for _, provider := range providers {
		if hidden[provider.GetId()] {
			for _, model := range provider.GetModels() {
				hiddenModels[model] = true
			}
		}
	}
	var shown []*apppb.Model
	for _, m := range list {
		if hiddenModels[m.GetId()] {
			continue
		}
		shown = append(shown, m)
	}
	return shown
}

// mayRunOwn refuses a session of agent the empty provider, its own
// configuration, where the user turned that off.
func mayRunOwn(tx state.Tx, agent, provider string) error {
	if provider != "" {
		return nil
	}
	off, err := ownOff(tx, agent)
	if err == nil && off {
		return invalid(ownOffText(agent))
	}
	return err
}

// ownOff says whether agent's own configuration is turned off.
func ownOff(tx state.Tx, agent string) (bool, error) {
	_, off, err := tx.Get(ownsOff, agent)
	return off, err
}

func loadAgent(tx state.Tx, id string) (*apppb.Agent, error) {
	b, _, err := tx.Get(agents, id)
	if err != nil {
		return nil, err
	}
	agent := &apppb.Agent{}
	return agent, proto.Unmarshal(b, agent)
}
