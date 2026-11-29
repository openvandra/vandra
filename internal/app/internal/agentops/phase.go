// Package agentops holds the rules every agent install and update runs
// by: its phases, the moves between them, and its bounds.
package agentops

import (
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// The bounds of operations, as app.proto states them.
const (
	// MaxPending is how many operations not ended a Node holds.
	MaxPending = 8
	// MaxEnded is how many ended operations it keeps, each for Kept.
	MaxEnded = 32
	Kept     = 24 * time.Hour
	// Timeout bounds an installer's run; KillAfter is how long a stopped
	// one has to end before its process tree is killed.
	Timeout   = 15 * time.Minute
	KillAfter = 5 * time.Second
	// MaxOutput bounds the output kept of an operation, sent in chunks of
	// at most Chunk.
	MaxOutput = 1 << 20
	Chunk     = 16 << 10
)

// moves lists the phases each phase may go to.
var moves = map[apppb.AgentPhase][]apppb.AgentPhase{
	apppb.AgentPhase_AGENT_PHASE_WAITING:   {apppb.AgentPhase_AGENT_PHASE_RUNNING, apppb.AgentPhase_AGENT_PHASE_FAILED, apppb.AgentPhase_AGENT_PHASE_CANCELED},
	apppb.AgentPhase_AGENT_PHASE_RUNNING:   {apppb.AgentPhase_AGENT_PHASE_VERIFYING, apppb.AgentPhase_AGENT_PHASE_FAILED, apppb.AgentPhase_AGENT_PHASE_CANCELED, apppb.AgentPhase_AGENT_PHASE_INTERRUPTED},
	apppb.AgentPhase_AGENT_PHASE_VERIFYING: {apppb.AgentPhase_AGENT_PHASE_SUCCEEDED, apppb.AgentPhase_AGENT_PHASE_FAILED, apppb.AgentPhase_AGENT_PHASE_INTERRUPTED},
}

// CanMove says an operation in from may go to to.
func CanMove(from, to apppb.AgentPhase) bool {
	for _, p := range moves[from] {
		if p == to {
			return true
		}
	}
	return false
}

// Final says an operation in p has ended.
func Final(p apppb.AgentPhase) bool {
	switch p {
	case apppb.AgentPhase_AGENT_PHASE_SUCCEEDED, apppb.AgentPhase_AGENT_PHASE_FAILED, apppb.AgentPhase_AGENT_PHASE_CANCELED, apppb.AgentPhase_AGENT_PHASE_INTERRUPTED:
		return true
	}
	return false
}

// Recovered is the phase an operation found in p when the Node starts
// goes to: one the Node was running is interrupted, never run again; one
// waiting waits on.
func Recovered(p apppb.AgentPhase) apppb.AgentPhase {
	switch p {
	case apppb.AgentPhase_AGENT_PHASE_RUNNING, apppb.AgentPhase_AGENT_PHASE_VERIFYING:
		return apppb.AgentPhase_AGENT_PHASE_INTERRUPTED
	}
	return p
}
