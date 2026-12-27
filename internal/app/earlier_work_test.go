package app

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// holding is an agent whose session's process carries earlier work that
// holds its turns while held is set, and that says when it settles,
// unless old. It cannot say whether it holds while failing, and notes
// the provider it was asked about. Stopping the process ends the work.
// Its process may begin a turn of its own, as wakes.
type holding struct {
	*wakes
	held      *atomic.Bool
	failing   *atomic.Bool
	uncertain *atomic.Bool
	askedOn   *atomic.Pointer[string]
	old       bool
	turns     *atomic.Int32
	stops     chan string
	settles   *atomic.Pointer[func(string)]
}

func (h holding) Turn(ctx context.Context, s SessionRef, p Prompt, out Output) error {
	h.turns.Add(1)
	return h.wakes.Turn(ctx, s, p, out)
}

func (h holding) Held(_ context.Context, s SessionRef) (bool, error) {
	on := ""
	if s.Provider != nil {
		on = s.Provider.ID
	}
	h.askedOn.Store(&on)
	if h.uncertain.Load() {
		return false, ErrEarlierWork
	}
	if h.failing.Load() {
		return false, errors.New("the plugin is starting again")
	}
	return h.held.Load(), nil
}

func (h holding) Settles(settled func(string)) { h.settles.Store(&settled) }

func (holding) ProviderDialects() []string { return []string{dMessages} }

func (holding) ClaudeAccount() bool { return false }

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

func holdingFixture(t *testing.T, old bool, setup ...func(*App)) (*fixture, holding) {
	var h holding
	f := newFixtureWith(t, func(g *gate) Agent {
		h = holding{wakes: &wakes{gate: g}, held: new(atomic.Bool), failing: new(atomic.Bool), uncertain: new(atomic.Bool), askedOn: new(atomic.Pointer[string]),
			old: old, turns: new(atomic.Int32), stops: make(chan string, 4), settles: new(atomic.Pointer[func(string)])}
		h.held.Store(true)
		return h
	}, append([]func(*App){func(a *App) { a.workWait = 50 * time.Millisecond; a.workPoll = time.Millisecond }}, setup...)...)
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
	// Done, but said only for another session: nothing asks again.
	f.eventually("no look pending", func() bool {
		f.app.mu.Lock()
		defer f.app.mu.Unlock()
		_, ok := f.app.retries[sid]
		return !ok
	})
	time.Sleep(20 * time.Millisecond)
	h.held.Store(false)
	h.settle("another session")
	time.Sleep(50 * time.Millisecond)
	if h.turns.Load() != 0 || !f.queueIndex(sid).GetWaitingForEarlierWork() {
		t.Fatal("another session's work let it run")
	}

	h.settle(sid)
	f.started("first")
	f.agent.release <- nil
	f.started("second")
	f.agent.release <- nil
	f.waitIdle(sid)
	if r := f.turn(2); r.GetPrompt() != "first" || r.GetOutcome().GetStatus() != apppb.TurnStatus_TURN_STATUS_COMPLETED || h.turns.Load() != 2 {
		t.Fatalf("held turn ran as %v after %d tries", r, h.turns.Load())
	}
}

// An agent that cannot say whether earlier work holds a queue, as while
// it starts again after saying all may have settled, leaves it waiting,
// and is asked again.
func TestEarlierWorkKeepsWaitingWhileTheAgentCannotSay(t *testing.T) {
	f, h := holdingFixture(t, false, func(a *App) { a.workWait = time.Minute })
	f.must("session.send", send("first"))
	f.eventually("held", func() bool { return f.queueIndex(sid).GetWaitingForEarlierWork() })
	h.failing.Store(true)
	h.held.Store(false)
	h.settle("")
	time.Sleep(50 * time.Millisecond)
	if h.turns.Load() != 0 || !f.queueIndex(sid).GetWaitingForEarlierWork() {
		t.Fatal("a queue its agent could not answer for was let go")
	}
	h.failing.Store(false)
	f.started("first")
	f.agent.release <- nil
	f.waitIdle(sid)
}

// An agent that never says whether earlier work holds a queue, though it
// says when work settles, leaves it failed and paused within the bound,
// its message kept.
func TestEarlierWorkFailsWhenTheAgentNeverSays(t *testing.T) {
	f, h := holdingFixture(t, false)
	f.must("session.send", send("kept"))
	f.eventually("held", func() bool { return f.queueIndex(sid).GetWaitingForEarlierWork() })
	h.failing.Store(true)
	h.settle(sid)
	f.eventually("failed", func() bool { return f.session(sid).GetLastTurn().GetCode() == "earlier_work" })
	if q := f.queueIndex(sid); !q.GetPaused() || q.GetWaitingForEarlierWork() || h.turns.Load() != 0 {
		t.Fatalf("failed queue %v after %d tries", q, h.turns.Load())
	}
	equal(t, queueTexts(f.queue(sid)), "kept")
}

// A queue held when the Node stops waits again once it starts, and runs
// once nothing holds it.
func TestEarlierWorkHoldsTheQueueAcrossARestart(t *testing.T) {
	f, h := holdingFixture(t, false)
	f.must("session.send", send("first"))
	f.eventually("held", func() bool { return f.queueIndex(sid).GetWaitingForEarlierWork() })
	f.stop()
	h.held.Store(false)
	f.restart()
	f.started("first")
	f.agent.release <- nil
	f.waitIdle(sid)
	if f.queueIndex(sid).GetWaitingForEarlierWork() || h.turns.Load() != 1 {
		t.Fatalf("after a restart: %v, %d tries", f.queueIndex(sid), h.turns.Load())
	}
}

// Where the agent's own configuration is off, the agent is asked about
// the provider standing in, which the turn would run on.
func TestEarlierWorkIsAskedAboutTheProviderStandingIn(t *testing.T) {
	f, h := holdingFixture(t, false, func(a *App) { a.Secrets = filepath.Join(t.TempDir(), "secrets") })
	f.must("provider.save", endpoint("relay-model"))
	f.app.recent.note("gate", pid, "relay-model", time.Now().UnixMilli())
	f.must("agent.setOwn", &apppb.SetAgentOwn{Agent: "gate", Off: proto.Bool(true)})
	f.must("session.send", send("first"))
	f.eventually("held", func() bool { return f.queueIndex(sid).GetWaitingForEarlierWork() })
	if on := h.askedOn.Load(); on == nil || *on != pid {
		t.Fatalf("asked about provider %v", on)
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

func TestEarlierWorkUnknownAtFirstSend(t *testing.T) {
	f, h := holdingFixture(t, false)
	h.uncertain.Store(true)
	f.must("session.send", send("kept"))
	f.eventually("held or started", func() bool {
		return h.turns.Load() != 0 || f.queueIndex(sid).GetPaused()
	})
	if h.turns.Load() != 0 || f.session(sid).GetLastTurn().GetCode() != "earlier_work" {
		t.Fatalf("unconfirmed dispatch: %d turns started", h.turns.Load())
	}
	equal(t, queueTexts(f.queue(sid)), "kept")
	h.held.Store(false)
	h.uncertain.Store(false)
	f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: f.queue(sid)[0].GetId(), Run: true})
	f.started("kept")
	f.agent.release <- nil
	f.waitIdle(sid)
	if h.turns.Load() != 1 || len(f.queue(sid)) != 0 {
		t.Fatal("expected one delivery after resuming the paused queue")
	}
}

func TestEarlierWorkUnknownThenSettled(t *testing.T) {
	f, h := holdingFixture(t, false, func(a *App) { a.workWait = time.Minute })
	h.uncertain.Store(true)
	f.must("session.send", send("kept"))
	f.eventually("waiting for identity", func() bool { return f.queueIndex(sid).GetWaitingForEarlierWork() })
	h.held.Store(false)
	h.uncertain.Store(false)
	f.started("kept")
	f.agent.release <- nil
	f.waitIdle(sid)
	if h.turns.Load() != 1 || len(f.queue(sid)) != 0 {
		t.Fatal("queued prompt was not delivered exactly once")
	}
}
