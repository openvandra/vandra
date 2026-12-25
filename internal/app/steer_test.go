package app

import (
	"context"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

func (g *gate) Steer(_ context.Context, _ SessionRef, p Prompt) error {
	if g.refuseSteers.Load() {
		select {
		case g.steered <- "refused":
		default:
		}
		return ErrNoTurn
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
	f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: b, Run: true})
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

type endingSteerer struct{ *gate }

func (g endingSteerer) Steer(ctx context.Context, _ SessionRef, p Prompt) error {
	g.steered <- p.Text
	<-ctx.Done()
	return ErrNoTurn
}

func TestRejectedSteeringKeepsOrderAtTurnEnd(t *testing.T) {
	for _, name := range []string{"closing first", "refusal first", "arrival before closing"} {
		t.Run(name, func(t *testing.T) { checkSteeringOrder(t, name) })
	}
}

func checkSteeringOrder(t *testing.T, order string) {
	f := newFixtureWith(t, func(g *gate) Agent { return endingSteerer{g} })
	create(f)
	f.must("session.send", send("original"))
	f.started("original")
	f.must("session.send", send("later"))
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "first", Steer: true})
	f.steered("first")
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "second", Steer: true})
	// Stop delivery, but hold the turn open until another steer has
	// committed between the refusal and the final queue transition.
	f.app.mu.Lock()
	active := f.app.active[sid]
	cancel, done := active.steeringCancel, active.steeringDone
	f.app.mu.Unlock()
	if order != "closing first" {
		// Simulate expiry of the delivery before the turn starts closing.
		cancel()
		<-done
	}
	if order != "arrival before closing" {
		f.app.finishSteering(active)
	}
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "last", Steer: true})
	if order == "arrival before closing" {
		if err := f.app.step(f.ctx, sid); err != nil {
			t.Fatal(err)
		}
		f.app.finishSteering(active)
	}
	f.agent.release <- nil
	for _, text := range []string{"first", "second", "last", "later"} {
		f.started(text)
		f.agent.release <- nil
	}
	f.waitIdle(sid)
	if len(f.agent.steered) != 0 || len(f.queue(sid)) != 0 {
		t.Fatal("unexpected extra steering or queued message")
	}
}

type acknowledgedSteer struct{ *gate }

func (g acknowledgedSteer) Steer(ctx context.Context, _ SessionRef, p Prompt) error {
	g.steered <- p.Told(nil)
	<-ctx.Done() // Return the acknowledgment only once finishSteering cancels delivery.
	return nil
}

func TestSteerAcknowledgedAtTurnEndStaysOffQueue(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return acknowledgedSteer{g} })
	create(f)
	f.must("session.send", send("first"))
	f.started("first")
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "more", Steer: true, SentId: sentNext})
	f.steered("more")
	f.agent.release <- nil
	f.waitIdle(sid)
	if q := f.queue(sid); len(q) != 0 || f.agent.replies.Load() != 1 {
		t.Fatalf("accepted steer replayed or queued: %d turns, queue %q", f.agent.replies.Load(), queueOf(q))
	}
	if sent := f.sentMessages(); len(sent) != 1 || sent[0].GetState() != apppb.SentMessage_STATE_STEERED {
		t.Fatalf("lost steering acknowledgment: %v", sent)
	}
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
	f.steered("refused")
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	f.waitIdle(sid)
	if q := f.queue(sid); q[0].GetSentId() != sentNext {
		t.Fatalf("steering lost its sent id: %v", q)
	}
	if sent := f.sentMessages(); len(sent) != 1 || sent[0].GetState() != apppb.SentMessage_STATE_QUEUED || sent[0].GetTurn() != "" {
		t.Fatalf("restored steering outcome %v", sent)
	}
	if q := queueOf(f.queue(sid)); q != "now,b" {
		t.Fatalf("queue %q", q)
	}
}
