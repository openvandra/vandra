package app

import (
	"context"
	"errors"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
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

// A turn not yet begun has no place in the transcript: what the agent
// recorded before it is not its prompt.
func TestATurnNotYetBegunKeepsItsPromptUnrecorded(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", send("hello"))
	f.started("hello")
	f.agent.release <- nil
	f.waitIdle(sid)

	next := &turn{record: &apppb.Turn{Id: turnID(2), Prompt: "again", Unrecorded: true}}
	if err := f.app.markRecorded(f.ctx, sid, next); err != nil {
		t.Fatal(err)
	}
	if !next.record.GetUnrecorded() {
		t.Fatal("an earlier prompt was taken for this turn's")
	}
}

func TestACancelledPromptRecordingCanBeRetried(t *testing.T) {
	f := newFixture(t)
	create(f)
	current := &turn{record: &apppb.Turn{Id: turnID(1), Prompt: "hello"}}
	if err := f.app.begin(f.ctx, sid, current); err != nil {
		t.Fatal(err)
	}
	if err := f.agent.write(ref(f.session(sid)), "user", "first", "hello"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.transcripts.refresh(f.ctx, sid); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(f.ctx)
	cancel()
	if err := f.app.markRecorded(ctx, sid, current); !errors.Is(err, context.Canceled) {
		t.Fatalf("recording after cancellation: %v", err)
	}
	if err := f.app.markRecorded(f.ctx, sid, current); err != nil {
		t.Fatal(err)
	}
	if r := f.turn(1); r == nil || r.GetUnrecorded() {
		t.Fatalf("retry left the prompt unrecorded: %v", r)
	}
}
