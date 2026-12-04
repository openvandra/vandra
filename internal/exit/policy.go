package exit

// LendingPolicy carries only the host Node's permission to lend an agent.
type LendingPolicy struct {
	Agent   string
	Bridges bool
	Own     bool
}
