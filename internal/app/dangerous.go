package app

import (
	"slices"

	"github.com/openvandra/vandra/internal/apppb"
)

// dangerous is the level the Node adds to every agent's: the agent runs
// at its own riskiest, and the Node approves each permission request it
// asks without waiting for a person.
const dangerous = "dangerous"

var dangerousLevel = &apppb.PermissionLevel{Id: dangerous, Label: "Dangerous",
	Description: "Approves every permission request without asking", Risk: apppb.PermissionRisk_PERMISSION_RISK_FULL}

// dangerousRisk ranks Dangerous above every level an agent declares, so
// no session reaches it through a starter's or another session's level.
const dangerousRisk = apppb.PermissionRisk_PERMISSION_RISK_FULL + 1

// maxApproved bounds the approvals a turn's record lists.
const maxApproved = 64

// levelsOf is agent's levels as clients and models see them: its own, the
// least risky first, then Dangerous. An agent without levels has none.
func levelsOf(agent Agent) []*apppb.PermissionLevel {
	own := agent.Permissions()
	if len(own) == 0 {
		return own
	}
	return append(slices.Clip(own), dangerousLevel)
}

// riskiest is agent's own riskiest level, the last listed of equals
// (as levels run from least to most risky).
func riskiest(agent Agent) string {
	best, r := "", apppb.PermissionRisk_PERMISSION_RISK_UNSPECIFIED-1
	for _, l := range agent.Permissions() {
		if l.GetRisk() >= r {
			best, r = l.GetId(), l.GetRisk()
		}
	}
	return best
}

// runAt has r name the level agent runs it at, its riskiest for
// Dangerous, and returns the level r named.
func runAt(agent Agent, r *SessionRef) string {
	level := r.Permission
	if level == dangerous {
		r.Permission = riskiest(agent)
	}
	return level
}

// capLimit is limit as a starter's: no riskier than an agent's own levels.
func capLimit(limit apppb.PermissionRisk) apppb.PermissionRisk {
	return min(limit, apppb.PermissionRisk_PERMISSION_RISK_FULL)
}

// allowOption is the option the Node approves p with: the first that
// allows once; none if p asks for the Node itself.
func allowOption(p *apppb.Permission) *apppb.Option {
	if p == nil || p.GetNode() {
		return nil
	}
	for _, o := range p.GetOptions() {
		if o.GetKind() == apppb.OptionKind_OPTION_KIND_ALLOW_ONCE {
			return o
		}
	}
	return nil
}
