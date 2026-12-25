package app

import (
	"errors"
	"fmt"
	"google.golang.org/protobuf/proto"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestDirectCompactionsKeepCancellationPauseUntilMessageRuns(t *testing.T) {
	f, g := newCompactFixture(t)
	f.must("session.send", send("first"))
	f.started("first")
	f.must("session.send", send("waiting"))
	f.must("session.send", send("second"))
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	f.waitIdle(sid)
	// Neither a transient failure nor a later success can replace the pause
	// with the outcome of the most recent compaction.
	for _, result := range []error{errors.New("503 service unavailable"), nil} {
		f.must("session.compact", urgentCompact())
		f.started("compact")
		if r := f.turnRecord(sid); r.StartReason != apppb.StartReason_START_REASON_DIRECT || !r.KeepQueuePaused {
			t.Fatalf("direct compaction %v", r)
		}
		g.release <- result
		f.waitIdle(sid)
		if got := queueKinds(f.queue(sid)); got != "waiting,second" || f.session(sid).Retry != nil {
			t.Fatalf("queue %q after %v", got, result)
		}
	}
	f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: f.queue(sid)[0].Id, Run: true})
	f.started("waiting")
	g.release <- nil
	f.started("second")
	g.release <- nil
	f.waitIdle(sid)
	f.must("session.compact", urgentCompact())
	f.started("compact")
	f.must("session.send", send("new"))
	g.release <- nil
	f.started("new")
	g.release <- nil
	f.waitIdle(sid)
}

func TestPausedCompactionAcrossRestart(t *testing.T) {
	for _, reason := range []apppb.StartReason{
		apppb.StartReason_START_REASON_CANCEL_COMPACT,
		apppb.StartReason_START_REASON_IDLE_COMPACT,
		apppb.StartReason_START_REASON_RUN,
		apppb.StartReason_START_REASON_DIRECT,
	} {
		for _, result := range []string{"success", "failure", "cancel"} {
			t.Run(reason.String()+"/"+result, func(t *testing.T) {
				f := newFixtureWith(t, func(g *gate) Agent { return resumableCompact{g} })
				create(f)
				setCompactSession(f, func(s *apppb.Session) { s.Native = "native" })
				f.stop()
				f.must("session.send", send("first"))
				if reason == apppb.StartReason_START_REASON_CANCEL_COMPACT {
					f.must("session.compact", urgentCompact())
				}
				f.must("session.send", send("waiting"))
				if reason == apppb.StartReason_START_REASON_RUN {
					f.must("session.compact", compactNow())
				}
				f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
				switch reason {
				case apppb.StartReason_START_REASON_RUN:
					f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: f.queue(sid)[1].Id, Run: true})
				case apppb.StartReason_START_REASON_IDLE_COMPACT:
					f.must("node.compactPolicy", &apppb.CompactPolicy{Enabled: proto.Bool(false)})
					f.must("session.compact", urgentCompact())
					f.must("node.compactPolicy", &apppb.CompactPolicy{Enabled: proto.Bool(true)})
					f.must("session.compact", urgentCompact())
				case apppb.StartReason_START_REASON_DIRECT:
					f.must("session.compact", urgentCompact())
				}
				if m := f.starting(sid); m.GetStartReason() != reason || !m.GetKeepQueuePaused() {
					t.Fatalf("selected %v", m)
				}
				if result == "cancel" {
					// Prequeue a second command independently of session.compact coalescing.
					next := &apppb.QueuedMessage{Priority: "urgent", Command: &apppb.QueuedCommand{Kind: &apppb.QueuedCommand_Compact{Compact: urgentCompact()}}}
					if err := f.submitAs(next); err != nil {
						t.Fatal(err)
					}
				}
				f.restart()
				f.started("compact")
				f.stopWith(ErrDetached)
				f.restart()
				f.started("summary-turn")
				if r := f.turnRecord(sid); r.StartReason != reason || !r.KeepQueuePaused {
					t.Fatalf("reattached %v", r)
				}
				want := apppb.TurnStatus_TURN_STATUS_COMPLETED
				waiting := "waiting"
				switch result {
				case "failure":
					f.agent.release <- errors.New("429 rate limit")
					want = apppb.TurnStatus_TURN_STATUS_FAILED
				case "cancel":
					q := f.queue(sid)
					f.must("queue.reorder", &apppb.ReorderQueue{SessionId: sid, Ids: []int64{q[1].Id, q[0].Id}})
					waiting = "<compact>,waiting"
					f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
					want = apppb.TurnStatus_TURN_STATUS_CANCELLED
				default:
					f.agent.release <- nil
				}
				f.waitIdle(sid)
				if got := queueKinds(f.queue(sid)); got != waiting || f.session(sid).GetLastTurn().GetStatus() != want || f.session(sid).Retry != nil {
					t.Fatalf("queue %q after restart: %v", got, f.session(sid))
				}
				f.stop()
				f.must("session.compact", urgentCompact())
				if !f.starting(sid).GetKeepQueuePaused() {
					t.Fatal("next compaction lost the pause")
				}
				// Finish the next compaction after LastTurn has been replaced.
				f.offered.Agent = &compactGate{gate: f.agent}
				f.restart()
				f.started("compact")
				f.agent.release <- nil
				f.waitIdle(sid)
				if got := queueKinds(f.queue(sid)); got != "waiting" || f.lastTurn(sid) != "TURN_STATUS_COMPLETED" {
					t.Fatalf("queue %q after second compaction: %v", got, f.session(sid))
				}
			})
		}
	}
}

func TestCancellationPauseClearsOnlyOnDrainOrMessageSuccess(t *testing.T) {
	for _, action := range []string{"empty", "remove", "success", "failure"} {
		t.Run(action, func(t *testing.T) {
			f, g := newCompactFixture(t)
			f.must("session.send", send("first"))
			f.started("first")
			if action != "empty" {
				f.must("session.send", send("waiting"))
			}
			f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
			f.waitIdle(sid)
			switch action {
			case "remove":
				f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: f.queue(sid)[0].Id})
			case "success", "failure":
				f.must("session.send", send("resume"))
				f.started("resume")
				if action == "failure" {
					g.release <- errors.New("failed")
				} else {
					g.release <- nil
					f.started("waiting")
					g.release <- nil
				}
				f.waitIdle(sid)
			}
			f.must("session.compact", urgentCompact())
			f.started("compact")
			f.must("session.send", send("new"))
			g.release <- nil
			if action != "failure" {
				f.started("new")
				g.release <- nil
			}
			f.waitIdle(sid)
			if action == "failure" && queueKinds(f.queue(sid)) != "waiting,new" {
				t.Fatalf("queue %v", f.queue(sid))
			}
		})
	}
}

func TestPausedCompactionRestoresPauseForNewArrivals(t *testing.T) {
	for _, result := range []error{nil, errors.New("503 service unavailable")} {
		t.Run(fmt.Sprint(result), func(t *testing.T) {
			f, g := newCompactFixture(t)
			f.must("session.send", send("first"))
			f.started("first")
			f.must("session.compact", urgentCompact())
			f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
			f.started("compact")
			f.must("session.send", send("arrived during compaction"))
			g.release <- result
			f.waitIdle(sid)
			f.must("session.compact", urgentCompact())
			f.started("compact")
			if r := f.turnRecord(sid); r.StartReason != apppb.StartReason_START_REASON_DIRECT || !r.KeepQueuePaused {
				t.Fatalf("lost pause on subsequent direct compaction: %v", r)
			}
			g.release <- nil
			f.waitIdle(sid)
			if got := queueKinds(f.queue(sid)); got != "arrived during compaction" {
				t.Fatalf("queue %q", got)
			}
		})
	}
}
