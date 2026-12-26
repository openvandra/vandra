package app

import (
	"context"
	"errors"
	"fmt"

	"google.golang.org/protobuf/proto"

	"strings"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"

	"github.com/openvandra/vandra/internal/apppb"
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
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sid})
	f.waitIdle(sid)
	f.reject("busy", "session.rewind", rewind)
	f.must("queue.remove", &apppb.Unqueue{SessionId: sid, Id: f.queue(sid)[0].GetId()})

	for _, bad := range []*apppb.RewindSession{
		{SessionId: sid, At: strings.Repeat("x", maxItemID+1)},
		{SessionId: sid, Turn: "../0000000000001"},
		{SessionId: sid, Turn: "1"},
	} {
		f.reject("invalid", "session.rewind", bad)
	}
	f.must("session.rewind", rewind)
}

func TestRewindRefusesPendingProcessChanges(t *testing.T) {
	f := newFixture(t)
	f.agent.bind = true
	create(f)
	f.turned("original")
	for _, phase := range []string{"asked stop", "asked start", "stopping", "starting"} {
		t.Run(phase, func(t *testing.T) {
			err := f.app.srv.Update(f.ctx, func(tx state.Tx) error {
				f.app.mu.Lock()
				if strings.HasPrefix(phase, "asked") {
					f.app.stopAsks[sid] = stopAsk{start: phase == "asked start"}
				} else {
					f.app.stopping[sid] = stopAsk{}
				}
				f.app.mu.Unlock()
				defer func() {
					f.app.mu.Lock()
					delete(f.app.stopAsks, sid)
					delete(f.app.stopping, sid)
					f.app.mu.Unlock()
				}()
				return f.app.rewind(tx, &apppb.RewindSession{SessionId: sid, Turn: turnID(1)})
			})
			var rejected *state.Rejection
			if !errors.As(err, &rejected) || rejected.Code != "busy" {
				t.Fatalf("rewind during %s: %v", phase, err)
			}
			if s := f.session(sid); s.GetNative() != "n1" || s.GetRewinds() != 0 {
				t.Fatalf("refused rewind changed session: %v", s)
			}
		})
	}
}

func TestRewindEditsAScannedExternalMessage(t *testing.T) {
	for _, continued := range []bool{false, true} {
		t.Run(fmt.Sprintf("continued=%t", continued), func(t *testing.T) {
			f := newFixture(t)
			f.agent.bind = true
			create(f)
			if continued {
				f.turned("before")
			} else {
				// An imported conversation has no Node-run turns.
				f.edit(sid, func(s *apppb.Session) { s.Native = "n1" })
			}
			r := SessionRef{ID: sid, Native: "n1"}
			for _, line := range [][3]string{{"user", "external-user", "from a terminal"}, {"agent", "external-answer", "done"}} {
				if err := f.agent.write(r, line[0], line[1], line[2]); err != nil {
					t.Fatal(err)
				}
			}
			var external *apppb.Turn
			for deadline := time.Now().Add(5 * time.Second); external == nil; {
				f.items(sid)
				f.app.pokeScan()
				for _, b := range f.rows(turnsOf(sid)) {
					r := &apppb.Turn{}
					if err := proto.Unmarshal(b, r); err != nil {
						t.Fatal(err)
					}
					if r.GetExternal() {
						external = r
					}
				}
				if time.Now().After(deadline) {
					t.Fatal("external message was not scanned")
				}
				time.Sleep(time.Millisecond)
			}
			if continued {
				f.turned("after")
			}
			f.must("session.rewind", &apppb.RewindSession{SessionId: sid, Turn: external.GetId()})
			if continued && (f.turn(1).GetRewound() || !f.turn(2).GetRewound()) {
				t.Fatalf("earlier and later Node turns: %v, %v", f.turn(1), f.turn(2))
			}
			f.turned("edited")
			if got := f.agent.natives[len(f.agent.natives)-1]; got != "" {
				t.Fatalf("edited turn resumed discarded conversation %q", got)
			}
		})
	}
}

type failingForkGate struct{ *gate }

func (g failingForkGate) Turn(ctx context.Context, session SessionRef, p Prompt, out Output) error {
	if session.Native == "" && session.ForkFrom != "" {
		return errors.New("claude: initialize: missing entry")
	}
	return g.gate.Turn(ctx, session, p, out)
}

func TestFailedRewindTurnKeepsOriginalTranscript(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return failingForkGate{g} })
	f.agent.bind = true
	create(f)
	f.turned("a")
	f.turned("b")

	f.must("session.rewind", &apppb.RewindSession{SessionId: sid, At: "r1", Turn: turnID(2)})
	f.must("session.send", send("retry"))
	f.waitIdle(sid)

	s := f.session(sid)
	if s.GetNative() != "" || s.GetForkFrom() != "n1" || s.GetForkAt() != "r1" {
		t.Fatalf("session state corrupted after failed rewind turn: %v", s)
	}
	if got := f.items(sid); len(got) == 0 {
		t.Fatal("original transcript disappeared after failed rewind turn")
	}
	// Another rewind still falls back to the original ForkFrom.
	f.must("session.rewind", &apppb.RewindSession{SessionId: sid, At: "r1", Turn: turnID(2)})
	if s := f.session(sid); s.GetForkFrom() != "n1" || s.GetRewinds() != 2 {
		t.Fatalf("second rewind lost original ForkFrom: %v", s)
	}
}
