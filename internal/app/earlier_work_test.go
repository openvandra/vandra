package app

import (
	"context"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// holding is an agent whose session's process carries earlier work that
// holds its turns while held is set, and that says when it settles,
// unless old. Stopping the process ends the work. Its process may begin
// a turn of its own, as wakes.
type holding struct {
	*wakes
	held    *atomic.Bool
	old     bool
	turns   *atomic.Int32
	stops   chan string
	settles *atomic.Pointer[func(string)]
}

func (h holding) Turn(ctx context.Context, s SessionRef, p Prompt, out Output) error {
	h.turns.Add(1)
	return h.wakes.Turn(ctx, s, p, out)
}

func (h holding) Held(context.Context, SessionRef) (bool, error) { return h.held.Load(), nil }

func (h holding) Settles(settled func(string)) { h.settles.Store(&settled) }

func (h holding) Declares(c reflect.Type) bool { return c != reflect.TypeFor[Settler]() || !h.old }

func (h holding) StopSession(context.Context, SessionRef) error {
	h.held.Store(false)
	h.stops <- "stop"
	h.settle(sid)
	return nil
}

func (h holding) StartSession(context.Context, SessionRef) error { return nil }

func (h holding) Processes(context.Context) (map[string]Process, error) { return nil, nil }

func (h holding) settle(id string) {
	if s := h.settles.Load(); s != nil {
		(*s)(id)
	}
}

func holdingFixture(t *testing.T, old bool) (*fixture, holding) {
	var h holding
	f := newFixtureWith(t, func(g *gate) Agent {
		h = holding{wakes: &wakes{gate: g}, held: new(atomic.Bool), old: old, turns: new(atomic.Int32),
			stops: make(chan string, 4), settles: new(atomic.Pointer[func(string)])}
		h.held.Store(true)
		return h
	}, func(a *App) { a.workWait = 50 * time.Millisecond; a.workPoll = time.Millisecond })
	create(f)
	return f, h
}

func (f *fixture) queueIndex(id string) *apppb.QueueIndex {
	f.t.Helper()
	var out *apppb.QueueIndex
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		q, err := loadQueue(tx, id)
		out = q.index
		return err
	}); err != nil {
		f.t.Fatal(err)
	}
	return out
}

func queueTexts(q []*apppb.QueuedMessage) []string {
	var out []string
	for _, m := range q {
		out = append(out, m.GetText())
	}
	return out
}

// A message held by earlier work stays first in the queue, with what is
// sent after it behind, and the session idle, starting no turn: what the
// process begins meanwhile is followed as a turn of its own. Once the
// work settles the queue runs in order.
func TestEarlierWorkHoldsTheQueueInOrder(t *testing.T) {
	f, h := holdingFixture(t, false)
	f.must("session.send", send("first"))
	f.eventually("held", func() bool { return f.queueIndex(sid).GetWaitingForEarlierWork() })
	f.must("session.send", send("second"))
	if s := f.session(sid); s.GetState() != apppb.SessionState_SESSION_STATE_IDLE || s.GetTurns() != 0 || h.turns.Load() != 0 {
		t.Fatalf("held message started: %v, %d tries", s, h.turns.Load())
	}
	equal(t, queueTexts(f.queue(sid)), "first", "second")

	var wait *apppb.EarlierWorkWait
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		row, _ := proto.Marshal(&apppb.AgentProcess{Provider: proto.String("")})
		if err := tx.Put(processesName, sid, row); err != nil {
			return err
		}
		var err error
		wait, err = earlierWorkWait(tx, sid)
		return err
	}); err != nil || wait.GetStillOn() != "gate" {
		t.Fatalf("read says it waits on %v: %v", wait, err)
	}

	h.wake()
	f.started("woken")
	f.agent.release <- nil
	f.waitIdle(sid)
	if r := f.turn(1); !r.GetWoken() || r.GetPrompt() != "" || f.queueIndex(sid).GetWaitingForEarlierWork() != true {
		t.Fatalf("the process's own turn: %v", r)
	}
	h.settle("another session")
	time.Sleep(20 * time.Millisecond)
	if h.turns.Load() != 0 {
		t.Fatal("another session's work let it run")
	}

	h.held.Store(false)
	h.settle("")
	f.started("first")
	f.agent.release <- nil
	f.started("second")
	f.agent.release <- nil
	f.waitIdle(sid)
	if r := f.turn(2); r.GetPrompt() != "first" || r.GetOutcome().GetStatus() != apppb.TurnStatus_TURN_STATUS_COMPLETED || h.turns.Load() != 2 {
		t.Fatalf("held turn ran as %v after %d tries", r, h.turns.Load())
	}
}

// Stopping the session's process ends the earlier work holding its queue,
// which then starts at once.
func TestStoppingEarlierWorkStartsTheHeldQueue(t *testing.T) {
	f, h := holdingFixture(t, false)
	f.must("session.send", send("after the stop"))
	f.eventually("held", func() bool { return f.queueIndex(sid).GetWaitingForEarlierWork() })
	f.must("process.stop", &apppb.StopSession{SessionId: sid})
	f.called(h.stops, "stop")
	f.started("after the stop")
	f.agent.release <- nil
	f.waitIdle(sid)
	if f.session(sid).GetLastTurn().GetStatus() != apppb.TurnStatus_TURN_STATUS_COMPLETED || f.queueIndex(sid).GetWaitingForEarlierWork() {
		t.Fatalf("after the stop: %v", f.session(sid).GetLastTurn())
	}
}

// An agent that does not say when earlier work settles is asked again
// within a bound; past it the message stays queued, failed and paused,
// for the user to send again.
func TestEarlierWorkWithoutSettlingLeavesTheMessageQueued(t *testing.T) {
	f, h := holdingFixture(t, true)
	f.must("session.send", send("kept"))
	f.eventually("failed", func() bool { return f.session(sid).GetLastTurn().GetCode() == "earlier_work" })
	q := f.queueIndex(sid)
	if !q.GetPaused() || q.GetWaitingForEarlierWork() || f.session(sid).GetTurns() != 0 || h.turns.Load() != 0 {
		t.Fatalf("failed queue %v after %d tries", q, h.turns.Load())
	}
	equal(t, queueTexts(f.queue(sid)), "kept")

	h.held.Store(false)
	f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: f.queue(sid)[0].GetId(), Run: true})
	f.started("kept")
	f.agent.release <- nil
	f.waitIdle(sid)
}
