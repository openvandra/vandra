package app

import (
	"strings"
	"testing"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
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
	f.must("session.unqueue", &apppb.Unqueue{SessionId: sid, Id: f.queue(sid)[0].GetId()})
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
	for range maxQueued {
		f.must("session.send", send("more"))
	}
	f.reject("busy", "session.send", send("one too many"))
	f.agent.release <- nil
}

func TestQueueWaitsAfterATurnThatDidNotComplete(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", send("a"))
	f.started("a")
	f.must("session.send", send("b"))
	f.must("session.send", send("c"))
	f.must("session.cancel", &apppb.CancelTurn{SessionId: sid})
	f.waitIdle(sid)
	if q := queueOf(f.queue(sid)); q != "b,c" || f.lastTurn(sid) != "TURN_STATUS_CANCELLED" {
		t.Fatalf("queue %q after %s", q, f.lastTurn(sid))
	}
	b, c := f.queue(sid)[0].GetId(), f.queue(sid)[1].GetId()
	f.must("session.unqueue", &apppb.Unqueue{SessionId: sid, Id: b})
	f.must("session.unqueue", &apppb.Unqueue{SessionId: sid, Id: c, Run: true})
	f.started("c")
	f.reject("not_found", "session.unqueue", &apppb.Unqueue{SessionId: sid, Id: c})
	f.must("session.send", send("d"))
	f.agent.release <- nil
	f.started("d")
	f.agent.release <- nil
	f.waitIdle(sid)
}
