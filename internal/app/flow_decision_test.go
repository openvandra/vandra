package app

import (
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestFlowDecisionStartsTheCheckedPromptOnlyOnce(t *testing.T) {
	f := newFixture(t)
	f.must("session.startFlow", &apppb.StartFlow{Id: sid, Agent: "gate", Cwd: t.TempDir(), Prompts: []string{"plan", "apply", "review"}, PauseBefore: []uint32{2}})
	f.started("plan")
	entry := f.flow()[1].Entry
	run := &apppb.Unqueue{SessionId: sid, Id: entry, Run: true, Decision: &apppb.FlowDecision{Prompt: "apply", Text: "Use the second option."}}
	f.reject("busy", "queue.remove", run)
	f.agent.release <- nil
	f.waitIdle(sid)
	for _, text := range []string{" \t", "bad\x00prompt"} {
		f.reject("invalid", "queue.edit", &apppb.EditQueued{SessionId: sid, Id: entry, Text: text})
	}
	f.must("queue.edit", &apppb.EditQueued{SessionId: sid, Id: entry, Text: "apply the plan"})
	f.reject("invalid", "queue.remove", run)
	run.Decision.Prompt = "apply the plan"
	f.stop()
	f.must("queue.remove", run)
	f.restart()
	f.started("apply the plan\n\nUse the second option.")
	f.reject("not_found", "queue.remove", run)
	f.agent.release <- nil
	f.started("review")
	f.agent.release <- nil
	f.waitIdle(sid)
	if later := f.flow()[2]; later.Turn != turnID(3) {
		t.Fatalf("review step = %v", later)
	}
}

func TestFlowDecisionRejectsInvalidAnswersWithoutChangingTheQueue(t *testing.T) {
	f := newFixture(t)
	f.must("session.startFlow", &apppb.StartFlow{Id: sid, Agent: "gate", Cwd: t.TempDir(), Prompts: []string{"plan", "apply", "review"}, PauseBefore: []uint32{2}})
	f.started("plan")
	f.agent.release <- nil
	f.waitIdle(sid)
	entry := f.flow()[1].Entry
	run := &apppb.Unqueue{SessionId: sid, Id: entry, Decision: &apppb.FlowDecision{Prompt: "apply", Text: "ok"}}
	f.reject("invalid", "queue.remove", run)
	run.Run = true
	for _, text := range []string{" \t", "bad\x00answer", strings.Repeat("x", maxPrompt-len("apply")-1)} {
		run.Decision.Text = text
		f.reject("invalid", "queue.remove", run)
	}
	if got := queueOf(f.queue(sid)); got != "apply,review" {
		t.Fatalf("changed queue = %q", got)
	}
}

func TestFlowDecisionCannotChangeAnAutomaticStep(t *testing.T) {
	f := newFixture(t)
	f.must("session.startFlow", &apppb.StartFlow{Id: sid, Agent: "gate", Cwd: t.TempDir(), Prompts: []string{"plan", "apply"}})
	f.started("plan")
	f.reject("invalid", "queue.remove", &apppb.Unqueue{SessionId: sid, Id: f.flow()[1].Entry, Run: true, Decision: &apppb.FlowDecision{Prompt: "apply", Text: "replace"}})
	f.agent.release <- nil
	f.started("apply")
}
