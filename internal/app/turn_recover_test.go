package app

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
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
func TestEarlierWorkWaitsWithoutAFailureAndStopCancels(t *testing.T) {
	f, calls := recoveryFixture(t, ErrEarlierWork, 2)
	f.must("session.send", send("waiting"))
	f.started("waiting")
	if calls.Load() != 3 || f.session(sid).GetLastTurn().GetCode() != "" || f.session(sid).GetTurns() != 1 {
		t.Fatal("wait became a failed turn")
	}
	f.agent.release <- nil
	f.waitIdle(sid)
	if f.session(sid).GetLastTurn().GetStatus() != apppb.TurnStatus_TURN_STATUS_COMPLETED {
		t.Fatal("recovered turn failed")
	}

	g, attempts := recoveryFixture(t, ErrEarlierWork, 10000)
	g.must("session.send", send("cancel waiting"))
	g.eventually("waiting", func() bool { return attempts.Load() > 0 })
	g.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	g.waitIdle(sid)
	if g.session(sid).GetLastTurn().GetStatus() != apppb.TurnStatus_TURN_STATUS_CANCELLED {
		t.Fatal("waiting turn was not cancelled")
	}
}
func TestEarlierWorkWaitIsBounded(t *testing.T) {
	f, _ := recoveryFixture(t, ErrEarlierWork, 10000)
	f.must("session.send", send("never settles"))
	f.waitIdle(sid)
	if f.session(sid).GetLastTurn().GetCode() != "earlier_work" || f.session(sid).GetTurns() != 1 {
		t.Fatal("missing Stop recovery after timeout")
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
