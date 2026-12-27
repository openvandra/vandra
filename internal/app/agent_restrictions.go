package app

import (
	"slices"
	"strings"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// useOf is how queued message m is run: a guest's, the Node's automated work,
// another session's, or else a person's from one of the Network's devices.
func useOf(m *apppb.QueuedMessage) apppb.AgentUse {
	switch {
	case m.GetGuest() != nil:
		return apppb.AgentUse_AGENT_USE_GUEST
	case m.GetTriggerSource() == apppb.TriggerSource_TRIGGER_SOURCE_NODE_THRESHOLD, m.GetRetry() > 0 || m.GetLimit() || m.GetWatch() != nil || m.GetFlowStep():
		return apppb.AgentUse_AGENT_USE_SCHEDULED
	case len(m.GetMessages()) > 0:
		return apppb.AgentUse_AGENT_USE_AGENT
	}
	return apppb.AgentUse_AGENT_USE_PERSON
}

// onOwnAccount says s's turns run on its agent's own account, which its
// restrictions are about; a session on a provider uses the provider's.
func onOwnAccount(s *apppb.Session) bool { return s.GetProvider() == "" }

// mayRun refuses use of s's agent as mayUse does, and enforces account
// restrictions for local agent accounts (including refusing signed-out or
// unprobed accounts).
func (a *App) mayRun(tx state.Tx, s *apppb.Session, use apppb.AgentUse) error {
	if _, terminal := as[TerminalAgent](a.agent(s.GetAgent())); terminal || s.GetNativeTerminal() {
		return invalid("send input through the native terminal")
	}
	if !onOwnAccount(s) {
		p, err := loadProvider(tx, s.GetProvider())
		if isNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if !isLocalAgentAccount(p.GetKind()) {
			return nil
		}
		if p.GetState() == apppb.AgentState_AGENT_STATE_SIGNED_OUT {
			return &state.Rejection{Code: "unavailable", Message: "account " + p.GetName() + " is signed out; sign in again to continue"}
		}
		if p.GetAccount() == nil {
			return &state.Rejection{Code: "forbidden", Message: "account " + p.GetName() + " has not reported its sign-in yet"}
		}
		return checkRestrictions("account "+p.GetName(), p.GetRestrictions(), use)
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
	return checkRestrictions("agent "+agent, row.GetRestrictions(), use)
}

func checkRestrictions(subject string, r *apppb.AgentRestrictions, use apppb.AgentUse) error {
	if !r.GetRestricted() || slices.Contains(r.GetAllowed(), use) {
		return nil
	}
	msg := subject + " does not allow " + useText(use) + " with the account it is signed in with"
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
