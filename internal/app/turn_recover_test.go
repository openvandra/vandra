package app

import (
	"context"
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
	f := newFixtureWith(t, func(g *gate) Agent { return recoveringGate{g, calls, why, count} })
	create(f)
	return f, calls
}

// settlingGate refuses turns for earlier work while blocked, and says when
// that work has settled as its Settler; stopping the session ends it.
type settlingGate struct {
	stopGate
	attempts *atomic.Int32
	blocked  *atomic.Bool
	settles  *atomic.Pointer[func(string)]
}

func (g settlingGate) Turn(ctx context.Context, s SessionRef, p Prompt, out Output) error {
	g.attempts.Add(1)
	if g.blocked.Load() {
		return ErrEarlierWork
	}
	return g.stopGate.Turn(ctx, s, p, out)
}

func (g settlingGate) Settles(settled func(string)) { g.settles.Store(&settled) }

func (g settlingGate) StopSession(ctx context.Context, s SessionRef) error {
	g.blocked.Store(false)
	return g.stopGate.StopSession(ctx, s)
}

func (g settlingGate) settle(id string) { (*g.settles.Load())(id) }

func settlingFixture(t *testing.T) (*fixture, *settlingGate, chan string) {
	calls := make(chan string, 4)
	var sg *settlingGate
	f := newFixtureWith(t, func(g *gate) Agent {
		sg = &settlingGate{stopGate: stopGate{gate: g, calls: calls, turning: new(atomic.Int32)}, attempts: new(atomic.Int32), blocked: new(atomic.Bool), settles: new(atomic.Pointer[func(string)])}
		sg.blocked.Store(true)
		return *sg
	})
	create(f)
	return f, sg, calls
}

// A turn refused for earlier work waits, past any bound, without failing
// or trying again, and runs as soon as the agent says the work settled.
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
	g.blocked.Store(false)
	g.settle(sid)
	f.started("new settings")
	f.agent.release <- nil
	f.waitIdle(sid)
	if f.session(sid).GetLastTurn().GetStatus() != apppb.TurnStatus_TURN_STATUS_COMPLETED || f.session(sid).GetTurns() != 1 {
		t.Fatalf("settled turn: %v", f.session(sid))
	}
}

// Stopping the session's process ends the earlier work at once and the
// waiting turn runs; cancelling the turn still ends it.
func TestStoppingEarlierWorkRunsTheWaitingTurn(t *testing.T) {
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
	f.must("session.send", send("cancelled while waiting"))
	f.eventually("waiting again", func() bool { return f.app.waitingEarlier(sid) })
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	f.waitIdle(sid)
	if f.session(sid).GetLastTurn().GetStatus() != apppb.TurnStatus_TURN_STATUS_CANCELLED {
		t.Fatal("waiting turn was not cancelled")
	}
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
