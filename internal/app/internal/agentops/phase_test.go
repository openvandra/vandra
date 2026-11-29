package agentops

import (
	"testing"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

func TestEndedOperationsNeverMove(t *testing.T) {
	for p := range apppb.AgentPhase_name {
		from := apppb.AgentPhase(p)
		if !Final(from) {
			continue
		}
		for q := range apppb.AgentPhase_name {
			if CanMove(from, apppb.AgentPhase(q)) {
				t.Fatalf("%v moves to %v", from, apppb.AgentPhase(q))
			}
		}
	}
}

func TestOperationsAreNeverRunAgainAfterAStop(t *testing.T) {
	for _, p := range []apppb.AgentPhase{apppb.AgentPhase_AGENT_PHASE_RUNNING, apppb.AgentPhase_AGENT_PHASE_VERIFYING} {
		if got := Recovered(p); got != apppb.AgentPhase_AGENT_PHASE_INTERRUPTED {
			t.Fatalf("%v recovers as %v", p, got)
		}
	}
	if CanMove(apppb.AgentPhase_AGENT_PHASE_VERIFYING, apppb.AgentPhase_AGENT_PHASE_CANCELED) {
		t.Fatal("a verified install can be canceled, though canceling undoes nothing")
	}
	if Recovered(apppb.AgentPhase_AGENT_PHASE_WAITING) != apppb.AgentPhase_AGENT_PHASE_WAITING {
		t.Fatal("a waiting operation does not wait on")
	}
}
