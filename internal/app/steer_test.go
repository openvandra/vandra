package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

func (g *gate) Steer(_ context.Context, _ SessionRef, p Prompt) error {
	if g.refuseSteers.Load() {
		return errors.New("gate: not now")
	}
	g.steered <- p.Told(nil)
	return nil
}

func (f *fixture) steered(want string) {
	f.t.Helper()
	select {
	case got := <-f.agent.steered:
		if got != want {
			f.t.Fatalf("steered with %q, want %q", got, want)
		}
	case <-time.After(5 * time.Second):
		f.t.Fatalf("not steered with %q", want)
	}
}

// A message sent to steer, or a queued one sent now, goes into the running
// turn, which goes on; the rest of the queue waits for it as before.
func TestSteeringGivesTheRunningTurnTheMessage(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", send("a"))
	f.started("a")
	f.must("session.send", send("b"))
	f.must("session.send", send("c"))
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "now", Steer: true})
	f.steered("now")
	b := f.queue(sid)[0].GetId()
	f.must("session.unqueue", &apppb.Unqueue{SessionId: sid, Id: b, Run: true})
	f.steered("b")
	s := f.session(sid)
	if q := queueOf(f.queue(sid)); q != "c" || s.GetState() != apppb.SessionState_SESSION_STATE_RUNNING {
		t.Fatalf("queue %q, %v", q, s.GetState())
	}
	f.agent.release <- nil
	f.started("c")
	f.agent.release <- nil
	f.waitIdle(sid)
}

// What the turn will not take waits first in the queue, and a turn that
// was stopped leaves it there for the user.
func TestASteerTheTurnRefusesWaitsFirst(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.agent.refuseSteers.Store(true)
	f.must("session.send", send("a"))
	f.started("a")
	f.must("session.send", send("b"))
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "now", Steer: true, SentId: sentNext})
	deadline := time.Now().Add(5 * time.Second)
	for queueOf(f.queue(sid)) != "now,b" {
		if time.Now().After(deadline) {
			t.Fatalf("queue %q", queueOf(f.queue(sid)))
		}
		time.Sleep(20 * time.Millisecond)
	}
	if q := f.queue(sid); q[0].GetSentId() != sentNext {
		t.Fatalf("steering lost its sent id: %v", q)
	}
	if sent := f.sentMessages(); len(sent) != 1 || sent[0].GetState() != apppb.SentMessage_STATE_QUEUED || sent[0].GetTurn() != "" {
		t.Fatalf("restored steering outcome %v", sent)
	}
	f.must("session.cancel", &apppb.CancelTurn{SessionId: sid})
	f.waitIdle(sid)
	if q := queueOf(f.queue(sid)); q != "now,b" {
		t.Fatalf("queue %q", q)
	}
}
