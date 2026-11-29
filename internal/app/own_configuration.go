package app

import (
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// ownsOff holds, by agent id, the agents whose own configuration the user
// turned off: kept, as the agents' rows are rebuilt when the Node starts.
const ownsOff = "own-off"

// ownOffText says a session asked for its agent's own configuration, which
// the user turned off.
func ownOffText(agent string) string {
	return "the own configuration of agent " + agent + " is off: choose a provider"
}

func (a *App) setOwnConfiguration(tx state.Tx, m *apppb.SetOwnConfiguration) error {
	if a.agent(m.GetAgent()) == nil {
		return &state.Rejection{Code: "unavailable", Message: "no agent " + m.GetAgent() + " on this Node"}
	}
	if m.GetOff() && len(a.dialects(m.GetAgent())) == 0 && !a.claudeAccount(m.GetAgent()) {
		return invalid("agent " + m.GetAgent() + " can use no provider: its own configuration stays on")
	}
	var err error
	if m.GetOff() {
		err = tx.Put(ownsOff, m.GetAgent(), []byte{1})
	} else {
		err = tx.Delete(ownsOff, m.GetAgent())
	}
	if err != nil {
		return err
	}
	agent, err := loadAgent(tx, m.GetAgent())
	if err != nil || agent.GetOwnOff() == m.GetOff() {
		return err
	}
	agent.OwnOff = m.GetOff()
	return putAgent(tx, m.GetAgent(), agent)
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
