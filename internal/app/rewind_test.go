package app

import (
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

func TestRewindTakesTheConversationBackThroughItsAgent(t *testing.T) {
	f := newFixture(t)
	f.agent.bind = true
	create(f)
	f.turned("a")
	f.turned("b")

	f.must("session.rewind", &apppb.RewindSession{SessionId: sid, At: "r1", Turn: turnID(2)})
	s := f.session(sid)
	if s.GetNative() != "" || s.GetForkFrom() != "n1" || s.GetForkAt() != "r1" || s.GetRewinds() != 1 {
		t.Fatalf("session %v", s)
	}
	if f.turn(1).GetRewound() || !f.turn(2).GetRewound() {
		t.Fatalf("turns %v, %v", f.turn(1), f.turn(2))
	}
	// The agent's session it leaves is free to be continued again.
	if _, bound := f.rows(natives)[pastID("gate", "n1")]; bound {
		t.Fatal("n1 is still bound")
	}

	// The next turn copies it through the item kept, as a copy is made.
	f.turned("c")
	if got := f.agent.forks[len(f.agent.forks)-1]; got != "n1@r1" {
		t.Fatalf("the turn forked %q", got)
	}
	if s := f.session(sid); s.GetNative() != "copy" {
		t.Fatalf("session %v", s)
	}
}

func TestRewindToTheStartLeavesNothingToRead(t *testing.T) {
	f := newFixture(t)
	f.agent.bind = true
	create(f)
	f.turned("a")
	if len(f.items(sid)) == 0 {
		t.Fatal("nothing read before")
	}

	f.must("session.rewind", &apppb.RewindSession{SessionId: sid, Turn: turnID(1)})
	if s := f.session(sid); s.GetNative() != "" || s.GetForkFrom() != "" || s.GetRewinds() != 1 {
		t.Fatalf("session %v", s)
	}
	// Read before it was taken back, its old transcript is read no more.
	for deadline := time.Now().Add(4 * time.Second); len(f.items(sid)) != 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("still read %v", f.items(sid))
		}
	}
	f.turned("again")
	if got := f.agent.forks[len(f.agent.forks)-1]; got != "@" || f.agent.natives[len(f.agent.natives)-1] != "" {
		t.Fatalf("the turn forked %q on %q", got, f.agent.natives[len(f.agent.natives)-1])
	}
}

func TestRewindWaitsForTheConversationToRest(t *testing.T) {
	f := newFixture(t)
	f.agent.bind = true
	create(f)
	rewind := &apppb.RewindSession{SessionId: sid, At: "r1", Turn: turnID(1)}
	// Nothing to take back before its agent has made a session.
	f.reject("invalid", "session.rewind", rewind)
	f.must("session.send", send("a"))
	f.started("a")
	f.reject("busy", "session.rewind", rewind)
	f.must("session.send", send("queued"))
	f.must("session.cancel", &apppb.CancelTurn{SessionId: sid})
	f.waitIdle(sid)
	f.reject("busy", "session.rewind", rewind)
	f.must("session.unqueue", &apppb.Unqueue{SessionId: sid, Id: f.queue(sid)[0].GetId()})

	for _, bad := range []*apppb.RewindSession{
		{SessionId: sid, At: strings.Repeat("x", maxItemID+1)},
		{SessionId: sid, Turn: "../0000000000001"},
		{SessionId: sid, Turn: "1"},
	} {
		f.reject("invalid", "session.rewind", bad)
	}
	f.must("session.rewind", rewind)
}
