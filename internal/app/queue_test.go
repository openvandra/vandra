package app

import (
	"strings"
	"testing"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

func queueOf(queue []*apppb.QueuedMessage) string {
	var out []string
	for _, q := range queue {
		out = append(out, q.GetText())
	}
	return strings.Join(out, ",")
}

func TestMessagesSentDuringATurnRunInOrderAfterIt(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", send("a"))
	f.started("a")
	f.must("session.send", send("b"))
	f.must("session.send", send("c"))
	if q := queueOf(f.queue(sid)); q != "b,c" {
		t.Fatalf("queue %q", q)
	}
	f.agent.release <- nil
	f.started("b")
	if q := queueOf(f.queue(sid)); q != "c" {
		t.Fatalf("queue %q", q)
	}
	f.agent.release <- nil
	f.started("c")
	f.agent.release <- nil
	f.waitIdle(sid)
	if s := f.session(sid); len(f.queue(sid)) != 0 || s.GetTurns() != 3 {
		t.Fatalf("session %v", s)
	}
}

func TestQueueingLeavesTheSessionRowAlone(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", send("a"))
	f.started("a")
	page, err := f.srv.Read(f.ctx, sessions, 0, 1000, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	f.must("session.send", send("b"))
	f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: f.queue(sid)[0].GetId()})
	f.must("session.send", send("c"))
	if changes, err := f.srv.Read(f.ctx, sessions, page.Head, 1000, 1<<20); err != nil || len(changes.Rows) != 0 {
		t.Fatalf("session changes %v, %v", changes.Rows, err)
	}
	f.agent.release <- nil
	f.started("c")
	f.agent.release <- nil
	f.waitIdle(sid)
}

func TestQueueIsBounded(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", send("a"))
	f.started("a")
	for range testQueueRoom.entries {
		f.must("session.send", send("more"))
	}
	f.reject("busy", "session.send", send("one too many"))
	// Steering held in the index counts against the same bytes.
	last := f.queue(sid)[0].GetId()
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		q, err := loadQueue(tx, sid)
		if err != nil {
			return err
		}
		q.index.Steering = append(q.index.Steering, &apppb.QueuedMessage{Text: strings.Repeat("s", int(testQueueRoom.bytes)-100)})
		return q.save()
	}); err != nil {
		t.Fatal(err)
	}
	f.reject("busy", "queue.edit", &apppb.EditQueued{SessionId: sid, Id: last, Text: strings.Repeat("e", 200)})
	f.agent.release <- nil
}

func TestQueueWaitsAfterATurnThatDidNotComplete(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", send("a"))
	f.started("a")
	f.must("session.send", send("b"))
	f.must("session.send", send("c"))
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	f.waitIdle(sid)
	if q := queueOf(f.queue(sid)); q != "b,c" || f.lastTurn(sid) != "TURN_STATUS_CANCELLED" {
		t.Fatalf("queue %q after %s", q, f.lastTurn(sid))
	}
	b, c := f.queue(sid)[0].GetId(), f.queue(sid)[1].GetId()
	f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: b})
	f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: c, Run: true})
	f.started("c")
	f.reject("not_found", "queue.remove", &apppb.Unqueue{SessionId: sid, Id: c})
	f.must("session.send", send("d"))
	f.agent.release <- nil
	f.started("d")
	f.agent.release <- nil
	f.waitIdle(sid)
}
