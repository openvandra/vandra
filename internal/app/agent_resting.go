package app

import "context"

// Resting is an agent that keeps processes for its sessions between
// turns.
type Resting interface {
	// StopResting ends those processes, with their holders; it is called
	// only while no turn of the agent runs and none of its sessions has
	// background tasks. The next turn starts its session's process anew.
	StopResting(ctx context.Context) error
}
