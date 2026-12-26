package app

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// noFork is an agent that cannot continue a copy of a conversation.
type noFork struct{ Agent }

func TestAnAgentThatDoesNotForkIsNotCopiedNorTakenBack(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return noFork{g} })
	f.agent.bind = true
	create(f)
	f.turned("a")
	f.reject("unavailable", "session.create", &apppb.CreateSession{Id: otherSid, Copy: sid, ForkAt: "r1"})
	f.reject("unavailable", "session.rewind", &apppb.RewindSession{SessionId: sid, At: "r1"})
	if s := f.session(sid); s.GetNative() != "n1" || s.GetRewinds() != 0 {
		t.Fatalf("session %v", s)
	}
}

// forkPoints is an agent that cannot continue a copy from item "r0", as
// one whose conversation was compacted since, and counts the processes
// it was asked to retire.
type forkPoints struct {
	*gate
	asked    *[]SessionRef
	prepared *int
}

func (a forkPoints) CheckFork(s SessionRef) error {
	*a.asked = append(*a.asked, s)
	if s.ForkAt == "r0" {
		return fmt.Errorf("%w: compacted since", ErrForkPoint)
	}
	return nil
}

func (a forkPoints) PrepareRewind(SessionRef) error {
	*a.prepared++
	return nil
}

// An item the agent cannot continue a copy from is refused before the
// session changes, with the agent's reason; one it can is taken.
func TestAForkPointTheAgentCannotGoOnFromIsRefused(t *testing.T) {
	var asked []SessionRef
	var prepared int
	f := newFixtureWith(t, func(g *gate) Agent { return forkPoints{gate: g, asked: &asked, prepared: &prepared} })
	f.agent.bind = true
	create(f)
	f.turned("a")
	f.turned("b")

	var r *state.Rejection
	err := f.do("session.rewind", &apppb.RewindSession{SessionId: sid, At: "r0", Turn: turnID(2)})
	if !errors.As(err, &r) || r.Code != "fork_point" || !strings.Contains(r.Message, "compacted since") {
		t.Fatalf("rewind to r0: %v", err)
	}
	if s := f.session(sid); s.GetNative() != "n1" || s.GetForkAt() != "" || s.GetRewinds() != 0 || f.turn(2).GetRewound() || prepared != 0 {
		t.Fatalf("session %v, turn 2 %v, prepared %d", s, f.turn(2), prepared)
	}
	if got := asked[len(asked)-1]; got.ForkFrom != "n1" || got.ForkAt != "r0" || got.Native != "" {
		t.Fatalf("asked about %+v", got)
	}
	f.reject("fork_point", "session.create", &apppb.CreateSession{Id: otherSid, Copy: sid, ForkAt: "r0"})
	if s := f.session(otherSid); s != nil {
		t.Fatalf("the refused copy was made: %v", s)
	}

	f.must("session.rewind", &apppb.RewindSession{SessionId: sid, At: "r1", Turn: turnID(2)})
	if s := f.session(sid); s.GetForkFrom() != "n1" || s.GetForkAt() != "r1" || prepared != 1 {
		t.Fatalf("session %v, prepared %d", s, prepared)
	}
	// Taken back to the start, nothing is asked.
	n := len(asked)
	f.must("session.rewind", &apppb.RewindSession{SessionId: sid, Turn: turnID(1)})
	if len(asked) != n {
		t.Fatalf("asked about %+v", asked[n:])
	}
}

// turned runs one turn of session sid to its end.
func (f *fixture) turned(prompt string) {
	f.t.Helper()
	f.must("session.send", send(prompt))
	f.started(prompt)
	f.agent.release <- nil
	f.waitIdle(sid)
}
