package app

import (
	"context"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type recoveringGate struct {
	*gate
	calls *atomic.Int32
	fail  error
	count int32
}

func (g recoveringGate) Turn(ctx context.Context, s SessionRef, p Prompt, out Output) error {
	if g.calls.Add(1) <= g.count {
		return g.fail
	}
	return g.gate.Turn(ctx, s, p, out)
}
func recoveryFixture(t *testing.T, why error, count int32) (*fixture, *atomic.Int32) {
	calls := new(atomic.Int32)
	f := newFixtureWith(t, func(g *gate) Agent { return recoveringGate{g, calls, why, count} }, func(a *App) { a.workWait = 30 * time.Millisecond; a.workPoll = time.Millisecond })
	create(f)
	return f, calls
}

// settlingGate refuses turns for earlier work while blocked, and says when
// that work has settled as its Settler, unless it restarted as an older
// plugin; stopping the session ends the work. Its process may begin a turn
// of its own, and a try may be held until released.
type settlingGate struct {
	stopGate
	attempts *atomic.Int32
	blocked  *atomic.Bool
	old      *atomic.Bool
	awake    *atomic.Bool
	hold     *atomic.Pointer[chan struct{}]
	settles  *atomic.Pointer[func(string)]
	woke     *atomic.Pointer[func(string)]
	followed chan string
}

func (g settlingGate) Turn(ctx context.Context, s SessionRef, p Prompt, out Output) error {
	g.attempts.Add(1)
	if g.blocked.Load() {
		if h := g.hold.Load(); h != nil {
			<-*h
		}
		return ErrEarlierWork
	}
	return g.stopGate.Turn(ctx, s, p, out)
}

func (g settlingGate) Declares(c reflect.Type) bool {
	return c != reflect.TypeFor[Settler]() || !g.old.Load()
}

func (g settlingGate) Settles(settled func(string)) { g.settles.Store(&settled) }

func (g settlingGate) StopSession(ctx context.Context, s SessionRef) error {
	g.blocked.Store(false)
	return g.stopGate.StopSession(ctx, s)
}

func (g settlingGate) Woken(woke func(string)) { g.woke.Store(&woke) }

func (g settlingGate) Awake(SessionRef) bool { return g.awake.Load() }

func (g settlingGate) FollowWoken(_ context.Context, s SessionRef, _ Output) error {
	if !g.awake.CompareAndSwap(true, false) {
		return ErrNoTurn
	}
	g.followed <- s.ID
	return nil
}

func (g settlingGate) settle(id string) { (*g.settles.Load())(id) }

func settlingFixture(t *testing.T) (*fixture, *settlingGate, chan string) {
	calls := make(chan string, 4)
	var sg *settlingGate
	f := newFixtureWith(t, func(g *gate) Agent {
		sg = &settlingGate{stopGate: stopGate{gate: g, calls: calls, turning: new(atomic.Int32)}, attempts: new(atomic.Int32),
			blocked: new(atomic.Bool), old: new(atomic.Bool), awake: new(atomic.Bool), hold: new(atomic.Pointer[chan struct{}]),
			settles: new(atomic.Pointer[func(string)]), woke: new(atomic.Pointer[func(string)]), followed: make(chan string, 4)}
		sg.blocked.Store(true)
		return *sg
	}, func(a *App) { a.workWait = 30 * time.Millisecond; a.workPoll = time.Millisecond })
	create(f)
	return f, sg, calls
}

// A turn refused for earlier work waits, past the bound of an agent that
// does not say when work settles, without failing or trying again. A turn
// the process begins meanwhile is followed, and the turn runs once the
// agent says the work settled, or starts again.
func TestEarlierWorkWaitsForItsSettling(t *testing.T) {
	f, g, _ := settlingFixture(t)
	f.must("session.send", send("new settings"))
	f.eventually("waiting", func() bool { return f.app.waitingEarlier(sid) })
	time.Sleep(50 * time.Millisecond)
	if g.attempts.Load() != 1 || f.session(sid).GetState() != apppb.SessionState_SESSION_STATE_RUNNING || f.session(sid).GetLastTurn() != nil {
		t.Fatalf("did not wait quietly: %d tries, %v", g.attempts.Load(), f.session(sid))
	}
	g.settle("another session")
	time.Sleep(20 * time.Millisecond)
	if g.attempts.Load() != 1 {
		t.Fatal("another session's work woke it")
	}
	g.awake.Store(true)
	(*g.woke.Load())(sid)
	if got := <-g.followed; got != sid {
		t.Fatalf("followed %q", got)
	}
	// It tries on waking, follows the turn, then tries again before waiting.
	f.eventually("waiting after following", func() bool { return f.app.waitingEarlier(sid) && g.attempts.Load() == 3 })
	g.blocked.Store(false)
	g.settle("")
	f.started("new settings")
	f.agent.release <- nil
	f.waitIdle(sid)
	if f.session(sid).GetLastTurn().GetStatus() != apppb.TurnStatus_TURN_STATUS_COMPLETED || f.session(sid).GetTurns() != 1 {
		t.Fatalf("settled turn: %v", f.session(sid))
	}
}

// A plugin started again without saying when work settles has the turn
// waiting on it fall back to its bound, rather than wait for nothing.
func TestEarlierWorkFallsBackOnAnAgentNoLongerSaying(t *testing.T) {
	f, g, _ := settlingFixture(t)
	f.must("session.send", send("held"))
	f.eventually("waiting", func() bool { return f.app.waitingEarlier(sid) })
	g.old.Store(true)
	g.settle("")
	f.waitIdle(sid)
	if f.session(sid).GetLastTurn().GetCode() != "earlier_work" {
		t.Fatalf("waited for nothing: %v", f.session(sid).GetLastTurn())
	}
}

// Stopping the session's process ends the earlier work at once and the
// held turn runs, even when the stop comes as it tries again; cancelling
// the turn still ends it.
func TestStoppingEarlierWorkRunsTheHeldTurn(t *testing.T) {
	f, g, calls := settlingFixture(t)
	f.must("session.send", send("after the stop"))
	f.eventually("waiting", func() bool { return f.app.waitingEarlier(sid) })
	f.must("process.stop", &apppb.StopSession{SessionId: sid})
	f.called(calls, "stop:")
	f.started("after the stop")
	f.agent.release <- nil
	f.waitIdle(sid)
	if f.session(sid).GetLastTurn().GetStatus() != apppb.TurnStatus_TURN_STATUS_COMPLETED {
		t.Fatalf("stopped earlier work cancelled the turn: %v", f.session(sid).GetLastTurn())
	}

	g.blocked.Store(true)
	f.must("session.send", send("stopped while trying"))
	f.eventually("waiting again", func() bool { return f.app.waitingEarlier(sid) })
	held := make(chan struct{})
	g.hold.Store(&held)
	tries := g.attempts.Load()
	g.settle(sid)
	f.eventually("trying again", func() bool { return g.attempts.Load() > tries && !f.app.waitingEarlier(sid) })
	f.must("process.stop", &apppb.StopSession{SessionId: sid})
	g.hold.Store(nil)
	close(held)
	f.called(calls, "stop:")
	f.started("stopped while trying")
	f.agent.release <- nil
	f.waitIdle(sid)
	if f.session(sid).GetLastTurn().GetStatus() != apppb.TurnStatus_TURN_STATUS_COMPLETED {
		t.Fatalf("a stop between tries cancelled the turn: %v", f.session(sid).GetLastTurn())
	}

	g.blocked.Store(true)
	f.must("session.send", send("cancelled while waiting"))
	f.eventually("waiting once more", func() bool { return f.app.waitingEarlier(sid) })
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	f.waitIdle(sid)
	if f.session(sid).GetLastTurn().GetStatus() != apppb.TurnStatus_TURN_STATUS_CANCELLED {
		t.Fatal("waiting turn was not cancelled")
	}
}

// An agent that does not say when work settles has the turn try again,
// within a bound.
func TestEarlierWorkWithoutSettlingRetriesWithinItsBound(t *testing.T) {
	f, calls := recoveryFixture(t, ErrEarlierWork, 2)
	f.must("session.send", send("waiting"))
	f.started("waiting")
	if calls.Load() != 3 || f.session(sid).GetLastTurn().GetCode() != "" {
		t.Fatal("bounded wait became a failed turn")
	}
	f.agent.release <- nil
	f.waitIdle(sid)
}

func TestTransientBeforeOutputRetriesOnce(t *testing.T) {
	for _, count := range []int32{1, 2} {
		t.Run(string(rune('0'+count)), func(t *testing.T) {
			f, calls := recoveryFixture(t, ErrTransient, count)
			f.must("session.send", send("same prompt"))
			if count == 1 {
				f.started("same prompt")
				f.agent.release <- nil
			}
			f.waitIdle(sid)
			want := apppb.TurnStatus_TURN_STATUS_COMPLETED
			if count == 2 {
				want = apppb.TurnStatus_TURN_STATUS_FAILED
			}
			s := f.session(sid)
			if calls.Load() != 2 || s.GetLastTurn().GetStatus() != want || s.GetTurns() != 1 || s.GetRetry() != nil {
				t.Fatalf("retry outcome: %v, calls %d", s, calls.Load())
			}
		})
	}
}
func TestARemovedListedModelNeedsAChoice(t *testing.T) {
	f := newProvidedFixture(t)
	f.must("provider.save", endpoint("old-model"))
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: sid, Cwd: t.TempDir(), Provider: pid, Model: "old-model"})
	f.must("provider.save", endpoint("new-model"))
	f.must("session.send", send("keep my choice"))
	f.waitIdle(sid)
	s := f.session(sid)
	if s.GetLastTurn().GetCode() != "model_unavailable" || s.GetModel() != "old-model" || len(f.agent.providers) != 0 {
		t.Fatalf("model silently changed or ran: %v", s)
	}
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, Provider: proto.String(pid), Model: proto.String("new-model"), Effort: proto.String("")})
	f.must("session.send", send("chosen"))
	f.started("chosen")
	f.agent.release <- nil
	f.waitIdle(sid)
	if f.session(sid).GetLastTurn().GetStatus() != apppb.TurnStatus_TURN_STATUS_COMPLETED {
		t.Fatal("new model failed")
	}
}
func TestOfflineBridgeNeedsAChoice(t *testing.T) {
	one, _, oneNodes, twoNodes := bridgeNodes(t)
	id, _ := bridgeTo(t, one, twoNodes.self, "gate", "")
	one.must("session.update", &apppb.UpdateSession{SessionId: sidA, Provider: proto.String(id), Model: proto.String(""), Effort: proto.String("")})
	oneNodes.setDown(true)
	one.must("session.send", &apppb.SendMessage{SessionId: sidA, Text: "offline"})
	one.waitIdle(sidA)
	s := one.session(sidA)
	if s.GetLastTurn().GetCode() != "bridge_unavailable" || s.GetProvider() != id {
		t.Fatalf("bridge silently changed or unclassified: %v", s)
	}
}

func TestProcessFailureAfterOutputDoesNotReplayThePrompt(t *testing.T) {
	f, calls := recoveryFixture(t, ErrTransient, 0)
	f.must("session.send", send("already answered"))
	f.started("already answered")
	f.agent.release <- ErrTransient
	f.waitIdle(sid)
	if calls.Load() != 1 || f.session(sid).GetRetry() != nil || f.session(sid).GetLastTurn().GetStatus() != apppb.TurnStatus_TURN_STATUS_FAILED {
		t.Fatal("replayed a turn after output")
	}
}

type acceptedWithoutEvents struct {
	*gate
	calls *atomic.Int32
}

func (g acceptedWithoutEvents) Turn(_ context.Context, _ SessionRef, _ Prompt, out Output) error {
	g.calls.Add(1)
	// The submit was accepted, but its acknowledgement and all events were lost.
	out.Submitted()
	return ErrTransient
}
func TestAcceptedSubmissionWithoutEventsIsNeverReplayed(t *testing.T) {
	calls := new(atomic.Int32)
	f := newFixtureWith(t, func(g *gate) Agent { return acceptedWithoutEvents{g, calls} })
	create(f)
	f.must("session.send", send("accepted without acknowledgement"))
	f.waitIdle(sid)
	s := f.session(sid)
	if calls.Load() != 1 || s.GetTurns() != 1 || s.GetRetry() != nil || s.GetLastTurn().GetStatus() != apppb.TurnStatus_TURN_STATUS_FAILED {
		t.Fatalf("accepted work replayed: calls %d, %v", calls.Load(), s)
	}
}
