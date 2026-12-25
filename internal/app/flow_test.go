package app

import (
	"errors"
	"strings"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestFlowAdvancesOnSuccessAndWaitsAfterFailure(t *testing.T) {
	f := newFixture(t)
	f.stop()
	f.must("session.startFlow", &apppb.StartFlow{
		Id: sid, Cwd: t.TempDir(), Agent: "gate", Prompts: []string{"plan", "implement", "review"},
	})
	f.restart()
	f.started("plan")
	if !f.session(sid).GetPromptFlow() {
		t.Fatal("flow is missing from the session list after restart")
	}
	if q := queueOf(f.queue(sid)); q != "implement,review" {
		t.Fatalf("queue %q", q)
	}
	f.agent.release <- nil
	f.started("implement")
	f.agent.release <- errors.New("cannot proceed")
	f.waitIdle(sid)
	if q := queueOf(f.queue(sid)); q != "review" || !strings.HasPrefix(f.lastTurn(sid), "TURN_STATUS_FAILED") {
		t.Fatalf("queue %q after %s", q, f.lastTurn(sid))
	}
	f.stop()
	f.restart()
	f.must("session.send", send("unrelated"))
	f.started("unrelated")
	f.agent.release <- nil
	f.eventually("unrelated turn to complete", func() bool { return f.turn(3).GetOutcome() != nil })
	if q := queueOf(f.queue(sid)); q != "review" {
		t.Fatalf("unrelated success released the failed flow after restart: queue %q", q)
	}
	f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: f.flow()[2].Entry, Run: true})
	f.started("review")
	f.agent.release <- nil
	f.waitIdle(sid)
}

func TestFlowRejectsWholeBatchBeforeStarting(t *testing.T) {
	f := newFixture(t)
	big := strings.Repeat("x", maxPrompt)
	m := &apppb.StartFlow{Id: sid, Cwd: t.TempDir(), Agent: "gate", Prompts: []string{"one", "two"}}
	if err := f.app.startFlow(nil, keywire.Peer{Role: keywire.RoleGuest}, m); err == nil {
		t.Fatal("guest started a flow")
	}
	for _, prompts := range [][]string{
		{"one"}, {"one", " "}, {"one", "bad\x00prompt"},
		{"one", big + "!"}, {big, big, big, big, "five"},
		strings.Fields(strings.Repeat("step ", maxFlowSteps+1)),
	} {
		m.Prompts = prompts
		f.reject("invalid", "session.startFlow", m)
	}
	create(f)
}

func TestFlowRequiresScheduledUseForLaterSteps(t *testing.T) {
	f := newFixture(t)
	f.restrict(apppb.AgentUse_AGENT_USE_PERSON)
	f.reject("forbidden", "session.startFlow", &apppb.StartFlow{
		Id: sid, Agent: "gate", Cwd: t.TempDir(), Prompts: []string{"first", "next"},
	})
	// Rejecting the second step also rolls back the session and first turn.
	create(f)
}

func (f *fixture) flow() []*apppb.FlowStep {
	f.t.Helper()
	index := &apppb.QueueIndex{}
	if err := proto.Unmarshal(f.rows(queueCollection(sid))[queueIndex], index); err != nil {
		f.t.Fatal(err)
	}
	return index.GetFlow()
}

func TestFlowKeepsStepsAcrossReattachmentAndWaitsForAnAnswer(t *testing.T) {
	c := &carryOn{}
	f := newFixtureWith(t, func(g *gate) Agent { c.gate = g; return c })
	f.must("session.startFlow", &apppb.StartFlow{Id: sid, Cwd: t.TempDir(), Agent: "gate", Prompts: []string{"plan", "question", "review"}})
	f.started("plan")
	f.stopWith(ErrDetached)
	f.restart()
	f.started("reattached")
	steps := f.flow()
	if len(steps) != 3 || steps[0].Turn != turnID(1) || f.turn(1).GetPrompt() != "plan" {
		t.Fatalf("after restart: %v", steps)
	}
	f.agent.release <- nil
	f.started("question")
	request := f.pending()
	// Sending now must not steer a scheduled step into a different turn.
	f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: steps[2].Entry, Run: true})
	if got := f.flow(); got[1].Turn != turnID(2) || got[2].Turn != "" || queueOf(f.queue(sid)) != "review" {
		t.Fatalf("at question: %v", got)
	}
	f.must("request.answer", answers(request.GetId(), "use the first option"))
	f.started("review")
	f.agent.release <- nil
	f.waitIdle(sid)
	for i, step := range f.flow() {
		if step.Turn != turnID(int64(i+1)) || f.turn(int64(i+1)).GetOutcome().GetStatus() != apppb.TurnStatus_TURN_STATUS_COMPLETED {
			t.Fatalf("step %d: %v", i, step)
		}
	}
}

func TestFlowDistinguishesDroppedStepsFromUnrelatedTurns(t *testing.T) {
	f := newFixture(t)
	f.stop()
	f.must("session.startFlow", &apppb.StartFlow{Id: sid, Cwd: t.TempDir(), Agent: "gate", Prompts: []string{"plan", "implement", "review"}})
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: f.flow()[1].Entry})
	f.restart()
	f.must("session.send", send("adjust"))
	f.started("adjust")
	f.agent.release <- nil
	f.eventually("adjustment to complete", func() bool { return f.turn(1).GetOutcome() != nil })
	if q := queueOf(f.queue(sid)); q != "review" {
		t.Fatalf("cancellation and removal released the last step: queue %q", q)
	}
	f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: f.flow()[2].Entry, Run: true})
	f.started("review")
	steps := f.flow()
	if !steps[0].Removed || !steps[1].Removed || steps[2].Turn != turnID(2) {
		t.Fatalf("after removal: %v", steps)
	}
	f.agent.release <- nil
	f.waitIdle(sid)
}

func TestFlowCannotContinueOverPendingRetry(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return &caller{gate: g} })
	f.must("session.startFlow", &apppb.StartFlow{Id: sid, Agent: "gate", Cwd: t.TempDir(), Prompts: []string{"fail once", "apply"}})
	f.waitIdle(sid)
	if f.session(sid).GetRetry() == nil {
		t.Fatal("missing pending retry")
	}
	run := &apppb.Unqueue{SessionId: sid, Id: f.flow()[1].Entry, Run: true}
	f.reject("busy", "queue.remove", run)
	f.must("session.retry", &apppb.RetrySession{SessionId: sid, Drop: true})
	f.must("queue.remove", run)
	f.waitIdle(sid)
	if f.turn(2).GetPrompt() != "apply" {
		t.Fatal("the step did not run after the retry was dropped")
	}
}
