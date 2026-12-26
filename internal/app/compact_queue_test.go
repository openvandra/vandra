package app

import (
	"errors"
	"strings"
	"testing"

	"github.com/openvandra/keywire/go/state"

	"github.com/openvandra/vandra/internal/apppb"
)

// queueKinds names a session's queue, a compaction as "<compact>".
func queueKinds(queue []*apppb.QueuedMessage) string {
	var out []string
	for _, q := range queue {
		if q.GetCommand().GetCompact() != nil {
			out = append(out, "<compact>")
		} else {
			out = append(out, q.GetText())
		}
	}
	return strings.Join(out, ",")
}

func compactNow() *apppb.CompactSession { return &apppb.CompactSession{SessionId: sid} }

func TestCompactionQueuesInOrderDuringATurn(t *testing.T) {
	f, g := newCompactFixture(t)
	f.must("session.send", send("a"))
	f.started("a")
	f.must("session.send", send("b"))
	f.must("session.compact", compactNow())
	f.must("session.compact", compactNow())
	f.must("session.send", send("/compact \n"))
	f.must("session.send", send("c"))
	if q := queueKinds(f.queue(sid)); q != "b,<compact>,c" {
		t.Fatalf("queue %q", q)
	}
	g.release <- nil
	f.started("b")
	g.release <- nil
	f.started("compact")
	if s := f.session(sid); queueKinds(f.queue(sid)) != "c" || s.GetTurns() != 3 {
		t.Fatalf("compaction turn %v", s)
	}
	g.release <- nil
	f.started("c")
	g.release <- nil
	f.waitIdle(sid)
	if g.calls.Load() != 1 || f.session(sid).GetTurns() != 4 {
		t.Fatalf("compactions %d, session %v", g.calls.Load(), f.session(sid))
	}
}

// A paused compaction run on a full Node waits for a slot, then keeps the
// rest of the queue paused, as it does when run with room.
func TestCompactionRunWhenFullKeepsThePause(t *testing.T) {
	f, g := newCompactFixture(t)
	f.must("session.send", send("a"))
	f.started("a")
	f.must("session.send", send("b"))
	f.must("session.compact", compactNow())
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	f.waitIdle(sid)
	// Run twice, as runQueuedEntry does when the Node has no slot.
	for range 2 {
		if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
			s, err := loadSession(tx, sid)
			if err != nil {
				return err
			}
			q, err := loadQueue(tx, sid)
			if err != nil {
				return err
			}
			entries, err := q.entries()
			if err != nil {
				return err
			}
			for _, e := range entries {
				if e.GetCommand().GetCompact() != nil {
					return f.app.runWhenAdmitted(q, s, e)
				}
			}
			return errors.New("no queued compaction")
		}); err != nil {
			t.Fatal(err)
		}
	}
	f.started("compact")
	g.release <- nil
	f.waitIdle(sid)
	if got := queueKinds(f.queue(sid)); got != "b" || !f.turn(2).GetKeepQueuePaused() {
		t.Fatalf("queue %q after the compaction: %v", got, f.turn(2))
	}
}

func TestQueuedCompactionCanBeRemovedOrRunButNotEdited(t *testing.T) {
	f, g := newCompactFixture(t)
	f.must("session.send", send("a"))
	f.started("a")
	f.must("session.compact", compactNow())
	f.must("session.send", send("b"))
	id := f.queue(sid)[0].GetId()
	f.reject("invalid", "queue.edit", &apppb.EditQueued{SessionId: sid, Id: id, Text: "text"})
	f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: id})
	f.must("session.compact", compactNow())
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	f.waitIdle(sid)
	if q := queueKinds(f.queue(sid)); q != "b,<compact>" {
		t.Fatalf("queue %q", q)
	}
	f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: f.queue(sid)[1].GetId(), Run: true})
	f.started("compact")
	g.release <- nil
	f.waitIdle(sid)
	if got := queueKinds(f.queue(sid)); got != "b" || !f.turn(2).GetKeepQueuePaused() {
		t.Fatalf("queue %q after running compaction: %v", got, f.turn(2))
	}
	f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: f.queue(sid)[0].Id, Run: true})
	f.started("b")
	g.release <- nil
	f.waitIdle(sid)
	if g.calls.Load() != 1 {
		t.Fatalf("%d compactions", g.calls.Load())
	}
}

func TestCompactionIsRefusedForAnAgentThatCannotWhileRunning(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", send("a"))
	f.started("a")
	f.reject("unsupported", "session.compact", compactNow())
	// The agent's own command, if it has one, stays a message.
	f.must("session.send", send("/compact"))
	if q := queueKinds(f.queue(sid)); q != "/compact" {
		t.Fatalf("queue %q", q)
	}
	f.agent.release <- nil
	f.started("/compact")
	f.agent.release <- nil
	f.waitIdle(sid)
}

func TestQueuedEntriesSurviveARestartInOrder(t *testing.T) {
	f, g := newCompactFixture(t)
	f.stop()
	f.must("session.compact", compactNow())
	f.must("session.send", send("b"))
	f.must("session.compact", compactNow())
	if s := f.session(sid); f.starting(sid).GetCommand().GetCompact() == nil || queueKinds(f.queue(sid)) != "b,<compact>" {
		t.Fatalf("before restart %v", s)
	}
	f.restart()
	f.started("compact")
	g.release <- nil
	f.started("b")
	g.release <- nil
	f.started("compact")
	g.release <- nil
	f.waitIdle(sid)
	if g.calls.Load() != 2 || f.session(sid).GetTurns() != 3 {
		t.Fatalf("compactions %d, session %v", g.calls.Load(), f.session(sid))
	}
}

func TestFailedCompactionNeverSchedulesMessageRetry(t *testing.T) {
	for _, path := range []string{"direct", "queue", "run"} {
		t.Run(path, func(t *testing.T) {
			f, g := newCompactFixture(t)
			if path == "direct" {
				f.must("session.compact", compactNow())
			} else {
				f.must("session.send", send("first"))
				f.started("first")
				f.must("session.compact", compactNow())
				if path == "queue" {
					g.release <- nil
				} else {
					g.release <- errors.New("failed")
					f.waitIdle(sid)
					f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: f.queue(sid)[0].Id, Run: true})
				}
			}
			f.started("compact")
			f.must("session.send", send("waiting"))
			g.release <- errors.New("503 service unavailable")
			f.waitIdle(sid)
			if s := f.session(sid); s.Retry != nil || s.LastTurn.Continued || queueKinds(f.queue(sid)) != "waiting" {
				t.Fatalf("unexpected resume after compaction failure: %v", s)
			}
		})
	}
}
