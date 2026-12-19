package app

import (
	"fmt"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func (f *fixture) memoryAt(available uint64) {
	f.t.Helper()
	if err := f.app.publishResources(f.ctx, &apppb.MachineResources{TotalBytes: proto.Uint64(100), AvailableBytes: &available}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) waitingForMemory(text string) {
	f.t.Helper()
	for {
		var q apppb.QueueIndex
		if err := proto.Unmarshal(f.rows(queueCollection(sid))[queueIndex], &q); err != nil {
			f.t.Fatal(err)
		}
		if q.GetWaitingForMemory() && q.GetStarting().GetText() == text {
			return
		}
		select {
		case got := <-f.agent.started:
			f.t.Fatalf("started %q during critical pressure", got)
		case <-f.ctx.Done():
			f.t.Fatalf("did not hold %q, queue %v", text, &q)
		case <-time.After(time.Millisecond):
		}
	}
}

func TestMemoryWaitDoesNotRescheduleItself(t *testing.T) {
	a := New()
	srv := openState(a, memStore())
	f := &fixture{t: t, ctx: t.Context(), app: a, srv: srv}
	f.must("node.setMemoryPolicy", &apppb.MemoryPolicy{HoldTurns: true})
	f.memoryAt(1)
	if err := srv.Update(f.ctx, func(tx state.Tx) error {
		q, err := loadQueue(tx, sid)
		if err != nil {
			return err
		}
		q.index.Starting = &apppb.QueuedMessage{Text: "wait"}
		_, err = a.holdForMemory(q)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, scheduled := a.dirty[sid]; scheduled {
		t.Fatal("held turn scheduled itself under unchanged pressure")
	}
	f.memoryAt(10)
	if _, scheduled := a.dirty[sid]; !scheduled {
		t.Fatal("recovery did not schedule the held turn")
	}
}

func TestMemoryPolicyHoldsOnlyPendingTurns(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.memoryAt(4)
	f.must("session.send", send("running"))
	f.started("running")
	f.must("node.setMemoryPolicy", &apppb.MemoryPolicy{HoldTurns: true})
	f.must("session.send", send("next"))
	f.agent.release <- nil
	f.waitingForMemory("next")
	f.must("session.send", send("last"))
	f.memoryAt(5)
	f.started("next")
	f.agent.release <- nil
	f.started("last")
	f.agent.release <- nil
	f.waitIdle(sid)
	if f.session(sid).GetTurns() != 3 {
		t.Fatal("incorrect number of turns")
	}
}

func TestMemoryPolicyCancelAndDisable(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("node.setMemoryPolicy", &apppb.MemoryPolicy{HoldTurns: true})
	f.memoryAt(0)
	f.must("session.send", send("cancel"))
	f.waitingForMemory("cancel")
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	f.waitIdle(sid)
	f.must("session.send", send("resume"))
	f.waitingForMemory("resume")
	f.must("node.setMemoryPolicy", &apppb.MemoryPolicy{})
	f.started("resume")
	f.agent.release <- nil
	f.waitIdle(sid)
	if f.session(sid).GetTurns() != 1 {
		t.Fatal("cancelled entry became a turn")
	}
}

func TestHeldTurnRechecksPressureAfterRestart(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("node.setMemoryPolicy", &apppb.MemoryPolicy{HoldTurns: true})
	f.memoryAt(2)
	f.must("session.send", send("before restart"))
	f.waitingForMemory("before restart")
	f.stop()
	f.app = New(f.offered)
	f.srv = openState(f.app, f.store)
	f.memoryAt(1)
	f.start()
	f.must("session.send", send("after restart"))
	f.waitingForMemory("before restart")
	if err := f.app.publishResources(f.ctx, &apppb.MachineResources{}); err != nil {
		t.Fatal(err)
	}
	f.started("before restart")
	f.agent.release <- nil
	f.started("after restart")
	f.agent.release <- nil
	f.waitIdle(sid)
}

func TestMemoryPolicyHoldsDuringRapidSwapGrowth(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("node.setMemoryPolicy", &apppb.MemoryPolicy{HoldTurns: true})
	r := &apppb.MachineResources{
		TotalBytes: proto.Uint64(1000), AvailableBytes: proto.Uint64(300),
		SwapUsedBytes: proto.Uint64(400), RapidSwapGrowthBytes: proto.Uint64(50),
	}
	if err := f.app.publishResources(f.ctx, r); err != nil {
		t.Fatal(err)
	}
	f.must("session.send", send("wait for swap"))
	f.waitingForMemory("wait for swap")
	r.RapidSwapGrowthBytes = nil
	if err := f.app.publishResources(f.ctx, r); err != nil {
		t.Fatal(err)
	}
	f.started("wait for swap")
	f.agent.release <- nil
	f.waitIdle(sid)
}

func TestRejectedStopPreservesMemoryWait(t *testing.T) {
	f, _ := stopFixture(t)
	create(f)
	f.must("node.setMemoryPolicy", &apppb.MemoryPolicy{HoldTurns: true})
	f.memoryAt(1)
	f.must("session.send", send("resume"))
	f.waitingForMemory("resume")

	f.app.mu.Lock()
	for i := range maxStops {
		f.app.stopping[fmt.Sprintf("other-%d", i)] = struct{}{}
	}
	f.app.mu.Unlock()
	f.reject("busy", "process.stop", &apppb.StopSession{SessionId: sid})
	f.memoryAt(10)
	f.started("resume")
	f.agent.release <- nil
	f.waitIdle(sid)
}
