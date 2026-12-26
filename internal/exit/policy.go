package exit

import "github.com/openvandra/vandra/internal/apppb"

// LendingPolicy includes the Node's latest observations for this agent.
type LendingPolicy struct {
	Agent       string
	Bridges     bool
	Own         bool
	HomeAccount string                  `json:",omitempty"`
	HomeVersion string                  `json:",omitempty"`
	Plans       []*apppb.ProviderLimits `json:",omitempty"`
}
