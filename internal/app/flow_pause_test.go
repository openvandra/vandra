package app

import (
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestFlowCheckpointWaitsForADeviceThroughRestart(t *testing.T) {
	f := newFixture(t)
	f.must("session.startFlow", &apppb.StartFlow{Id: sid, Agent: "gate", Cwd: t.TempDir(), Prompts: []string{"plan", "implement", "review"}, PauseBefore: []uint32{2}})
	f.started("plan")
	steps := f.flow()
	if !steps[1].GetPauseBefore() {
		t.Fatal("lost the requested checkpoint")
	}
	run := &apppb.Unqueue{SessionId: sid, Id: steps[1].Entry, Run: true}
	f.reject("busy", "queue.remove", run)
	f.reject("invalid", "queue.reorder", &apppb.ReorderQueue{SessionId: sid, Ids: []int64{steps[2].Entry, steps[1].Entry}})
	f.must("session.send", send("unrelated"))
	f.agent.release <- nil
	f.started("unrelated")
	f.agent.release <- nil
	f.waitIdle(sid)
	f.stop()
	f.restart()
	f.must("session.send", send("clarify"))
	f.started("clarify")
	f.agent.release <- nil
	f.waitIdle(sid)
	if q := queueOf(f.queue(sid)); q != "implement,review" {
		t.Fatalf("skipped checkpoint: %q", q)
	}
	f.reject("invalid", "queue.remove", &apppb.Unqueue{SessionId: sid, Id: steps[2].Entry, Run: true})
	for _, role := range []keywire.Role{keywire.RoleGuest, 0} {
		for name, m := range map[string]proto.Message{
			"queue.remove":  run,
			"queue.reorder": &apppb.ReorderQueue{SessionId: sid, Ids: []int64{steps[1].Entry, steps[2].Entry}},
			"queue.edit":    &apppb.EditQueued{SessionId: sid, Id: steps[1].Entry, Text: "changed"},
		} {
			payload, err := proto.Marshal(m)
			if err != nil {
				t.Fatal(err)
			}
			err = f.srv.Update(f.ctx, func(tx state.Tx) error {
				return f.app.commands()[name](f.ctx, state.Call{Peer: keywire.Peer{Role: role}, Tx: tx, Payload: payload})
			})
			if rejected(err) != "forbidden" {
				t.Fatalf("%s from role %v: %v", name, role, err)
			}
		}
	}
	f.must("queue.remove", run)
	f.started("implement")
	f.reject("not_found", "queue.remove", run)
	f.agent.release <- nil
	f.started("review")
	f.agent.release <- nil
	f.waitIdle(sid)
	if f.flow()[2].Turn != turnID(5) {
		t.Fatal("remaining step did not follow the approved one")
	}
}

func TestFlowRejectsInvalidCheckpoints(t *testing.T) {
	f := newFixture(t)
	start := &apppb.StartFlow{Id: sid, Agent: "gate", Cwd: t.TempDir(), Prompts: []string{"plan", "review"}}
	for _, pauses := range [][]uint32{{0}, {1}, {3}, {2, 2}} {
		start.PauseBefore = pauses
		f.reject("invalid", "session.startFlow", start)
	}
	create(f)
}

func TestFlowRemovingFutureCheckpointHoldsItsSuccessor(t *testing.T) {
	f := newFixture(t)
	f.must("session.startFlow", &apppb.StartFlow{
		Id: sid, Agent: "gate", Cwd: t.TempDir(),
		Prompts:     []string{"plan", "implement", "review", "revise", "publish"},
		PauseBefore: []uint32{3},
	})
	f.started("plan")
	steps := f.flow()
	// Remove a later step, then its checkpoint, while an earlier step
	// is still queued. Only the surviving step after the checkpoint waits.
	for _, i := range []int{3, 2} {
		f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: steps[i].Entry})
	}
	f.agent.release <- nil
	f.started("implement")
	f.agent.release <- nil
	f.eventually("implementation to complete", func() bool { return f.turn(2).GetOutcome() != nil })
	if q := queueOf(f.queue(sid)); q != "publish" {
		t.Fatalf("removing a future checkpoint released its successor: queue %q", q)
	}
	f.stop()
	f.restart()
	f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: steps[4].Entry, Run: true})
	f.started("publish")
	f.agent.release <- nil
	f.waitIdle(sid)
}

func TestFlowCheckpointReleasesCapacityAndKeepsDeferredDecision(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.SessionLimits.MaxActive = 1 })
	dir := t.TempDir()
	f.must("session.create", &apppb.CreateSession{Id: sidA, Agent: "gate", Cwd: dir, Prompt: "busy"})
	f.started("busy")
	flow := &apppb.StartFlow{Id: sid, Agent: "gate", Cwd: dir, Prompts: []string{"plan", "apply"}, PauseBefore: []uint32{2}}
	f.reject("node_active_limit", "session.startFlow", flow)
	full := proto.CloneOf(flow)
	for len(full.Prompts) < maxFlowSteps {
		full.Prompts = append(full.Prompts, "review")
	}
	f.reject("node_active_limit", "session.startFlow", full)
	f.agent.release <- nil
	f.waitIdle(sidA)
	f.must("session.startFlow", flow)
	f.started("plan")
	f.agent.release <- nil
	f.waitIdle(sid)
	f.send(sidA, "other")
	f.started("other")
	run := &apppb.Unqueue{SessionId: sid, Id: f.flow()[1].Entry, Run: true, Decision: &apppb.FlowDecision{Prompt: "apply", Text: "approved"}}
	f.must("queue.remove", run)
	f.reject("invalid", "queue.remove", run)
	f.agent.release <- nil
	f.started("apply\n\napproved")
	f.agent.release <- nil
	f.waitIdle(sid)
}

func TestFlowCheckpointAllowsCompactionWithoutResuming(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return &compactGate{gate: g} })
	f.must("session.startFlow", &apppb.StartFlow{Id: sid, Agent: "gate", Cwd: t.TempDir(), Prompts: []string{"plan", "apply"}, PauseBefore: []uint32{2}})
	f.started("plan")
	setCompactSession(f, func(s *apppb.Session) { s.Native = "native" })
	f.must("session.compact", urgentCompact())
	f.agent.release <- nil
	f.started("compact")
	f.agent.release <- nil
	f.waitIdle(sid)
	if got := queueOf(f.queue(sid)); got != "apply" || !f.flow()[1].PauseBefore {
		t.Fatalf("lost checkpoint after compaction: %q", got)
	}
}
