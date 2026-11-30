package app

import (
	"testing"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

const (
	sentFirst = "sentfirstaaaaaaaaaaaaaaaaa"
	sentNext  = "sentnextaaaaaaaaaaaaaaaaaa"
)

func TestASentMessageKeepsItsDevicesIdUntilItsTurn(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "a", SentId: sentFirst})
	f.started("a")
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "b", SentId: sentNext})
	if q := f.queue(sid); len(q) != 1 || q[0].GetSentId() != sentNext {
		t.Fatalf("queue %v", q)
	}
	f.agent.release <- nil
	f.started("b")
	if first, next := f.turn(1), f.turn(2); first.GetSentId() != sentFirst || next.GetSentId() != sentNext {
		t.Fatalf("turns %v, %v", first, next)
	}
	f.agent.release <- nil
	f.waitIdle(sid)

	for _, id := range []string{"short", "UPPERCASEAAAAAAAAAAAAAAAAA", "../aaaaaaaaaaaaaaaaaaaaaaa"} {
		f.reject("invalid", "session.send", &apppb.SendMessage{SessionId: sid, Text: "c", SentId: id})
	}
}
