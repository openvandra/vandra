package app

import (
	"testing"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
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

// turned runs one turn of session sid to its end.
func (f *fixture) turned(prompt string) {
	f.t.Helper()
	f.must("session.send", send(prompt))
	f.started(prompt)
	f.agent.release <- nil
	f.waitIdle(sid)
}
