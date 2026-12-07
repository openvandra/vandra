package main

import (
	"errors"
	"slices"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/apppb"
)

func (e *exitEngines) refreshAccount(id string, account *apppb.AgentAccount, restrictions *apppb.AgentRestrictions, err error) {
	row := exitAgentStatus{Agent: id, State: "sign-in unknown"}
	switch {
	case errors.Is(err, app.ErrSignedOut):
		// A signed-out reading does not establish a different account.
		row.State = "signed out"
		row.Allowed = restrictions == nil || !restrictions.Restricted || slices.Contains(restrictions.Allowed, apppb.AgentUse_AGENT_USE_BRIDGE)
	case err == nil:
		row.State = account.GetLabel()
		if row.State == "" {
			row.State = "signed in"
		}
		row.Allowed = restrictions == nil || !restrictions.Restricted || slices.Contains(restrictions.Allowed, apppb.AgentUse_AGENT_USE_BRIDGE)
		row.Own = true
		// Another account or plan: its windows are learned again.
		e.windows.SignedIn(id, account)
	}
	e.mu.Lock()
	row.NoModels = row.Own && len(e.models[id]) == 0
	e.states[id] = row
	e.mu.Unlock()
}
