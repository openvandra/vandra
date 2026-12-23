package app

import (
	"slices"
	"strings"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
)

// useOf is how queued message m is run: a guest's, the Node's automated work,
// another session's, or else a person's from one of the Network's devices.
func useOf(m *apppb.QueuedMessage) apppb.AgentUse {
	switch {
	case m.GetGuest() != nil:
		return apppb.AgentUse_AGENT_USE_GUEST
	case m.GetRetry() > 0 || m.GetLimit() || m.GetWatch() != nil || m.GetFlowStep():
		return apppb.AgentUse_AGENT_USE_SCHEDULED
	case len(m.GetMessages()) > 0:
		return apppb.AgentUse_AGENT_USE_AGENT
	}
	return apppb.AgentUse_AGENT_USE_PERSON
}

// onOwnAccount says s's turns run on its agent's own account, which its
// restrictions are about; a session on a provider uses the provider's.
func onOwnAccount(s *apppb.Session) bool { return s.GetProvider() == "" }

// mayRun refuses use of s's agent as mayUse does, unless s runs on a
// provider.
func (a *App) mayRun(tx state.Tx, s *apppb.Session, use apppb.AgentUse) error {
	if _, terminal := as[TerminalAgent](a.agent(s.GetAgent())); terminal || s.GetNativeTerminal() {
		return invalid("send input through the native terminal")
	}
	if !onOwnAccount(s) {
		return nil
	}
	return mayUse(tx, s.GetAgent(), use)
}

// mayUse refuses use of agent where the restrictions its account reported
// do not allow it. A restricted agent whose account is not known yet
// allows nothing.
func mayUse(tx state.Tx, agent string, use apppb.AgentUse) error {
	row, err := loadAgent(tx, agent)
	if err != nil {
		return err
	}
	r := row.GetRestrictions()
	if !r.GetRestricted() || slices.Contains(r.GetAllowed(), use) {
		return nil
	}
	msg := "agent " + agent + " does not allow " + useText(use) + " with the account it is signed in with"
	if r.GetReason() != "" {
		msg += ": " + r.GetReason()
	}
	return &state.Rejection{Code: "forbidden", Message: msg}
}

func useText(use apppb.AgentUse) string {
	switch use {
	case apppb.AgentUse_AGENT_USE_PERSON:
		return "turns sent from a device"
	case apppb.AgentUse_AGENT_USE_AGENT:
		return "turns another session's agent asks for"
	case apppb.AgentUse_AGENT_USE_SCHEDULED:
		return "turns the Node starts by itself"
	case apppb.AgentUse_AGENT_USE_GUEST:
		return "turns a share's guest sends"
	case apppb.AgentUse_AGENT_USE_BRIDGE:
		return "turns bridged from another Node"
	}
	return strings.ToLower(use.String())
}
