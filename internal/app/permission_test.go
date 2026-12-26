package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// changingGate is a gate that can change level within a turn.
type changingGate struct {
	*gate
	set  chan SessionRef
	fail error
}

func (c *changingGate) SetPermission(_ context.Context, s SessionRef) error {
	c.set <- s
	return c.fail
}

func (f *fixture) until(what string, ok func(*apppb.Session) bool) {
	f.t.Helper()
	for !ok(f.session(sid)) {
		if f.ctx.Err() != nil {
			f.t.Fatalf("never %s: %v", what, f.session(sid))
		}
		time.Sleep(time.Millisecond)
	}
}

func appliedIs(level string, rev int64) func(*apppb.Session) bool {
	return func(s *apppb.Session) bool {
		a := s.GetApplied()
		return a.GetLevel() == level && a.GetRevision() == rev && a.GetError() == ""
	}
}

func setPermission(level string, rev int64) *apppb.UpdateSession {
	return &apppb.UpdateSession{SessionId: sid, Permission: proto.String(level), PermissionRevision: proto.Int64(rev)}
}

func TestPermissionDefaultsAndIsValidated(t *testing.T) {
	f := newFixture(t)
	create(f)
	if s := f.session(sid); s.GetPermission() != "ask" || s.GetPermissionRevision() != 1 {
		t.Fatalf("session %v", s)
	}
	other := "secondaaaaaaaaaaaaaaaaaaaa"
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: other, Cwd: t.TempDir(), Permission: "full"})
	if s := f.session(other); s.GetPermission() != "full" {
		t.Fatalf("session %v", s)
	}
	f.reject("invalid", "session.create", &apppb.CreateSession{Agent: "gate", Id: "aaaaaaaaaaaaaaaaaaaaaaaaaa", Cwd: t.TempDir(), Permission: "root"})
}

// A change based on an older revision would undo one the client has not
// seen, so it is refused.
func TestSetPermissionChecksTheRevision(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.reject("stale", "session.update", setPermission("full", 0))
	f.reject("invalid", "session.update", setPermission("root", 1))
	f.reject("invalid", "session.update", setPermission("", 1))
	f.must("session.update", setPermission("full", 1))
	f.reject("stale", "session.update", setPermission("ask", 1))
	if s := f.session(sid); s.GetPermission() != "full" || s.GetPermissionRevision() != 2 {
		t.Fatalf("session %v", s)
	}
}

func TestPermissionChangeTakesTheNextTurn(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "a"})
	f.started("a")
	f.until("applied ask", appliedIs("ask", 1))
	f.must("session.update", setPermission("full", 1))
	time.Sleep(20 * time.Millisecond)
	if a := f.session(sid).GetApplied(); a.GetLevel() != "ask" {
		t.Fatalf("applied %v before the agent took it", a)
	}
	f.agent.release <- nil
	f.waitIdle(sid)
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "b"})
	f.started("b")
	f.until("applied full", appliedIs("full", 2))
	f.agent.release <- nil
	f.waitIdle(sid)
	equal(t, f.agent.levels, "ask", "full")
}

func TestPermissionChangeWithinATurn(t *testing.T) {
	var c *changingGate
	f := newFixtureWith(t, func(g *gate) Agent {
		c = &changingGate{gate: g, set: make(chan SessionRef, 1)}
		return c
	})
	create(f)
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "a"})
	f.started("a")
	f.must("session.update", setPermission("full", 1))
	if s := <-c.set; s.Permission != "full" {
		t.Fatalf("set %v", s)
	}
	f.until("applied full", appliedIs("full", 2))

	// A change the agent refuses is reported, and the level in force stays.
	c.fail = errors.New("refused")
	f.must("session.update", setPermission("ask", 2))
	<-c.set
	f.until("refusal reported", func(s *apppb.Session) bool {
		return s.GetApplied().GetError() == "refused" && s.GetApplied().GetLevel() == "full"
	})
	f.agent.release <- nil
	f.waitIdle(sid)
}

func TestPermissionFailureRecordsFailedRevisionAndResistsStaleApplied(t *testing.T) {
	var c *changingGate
	f := newFixtureWith(t, func(g *gate) Agent {
		c = &changingGate{gate: g, set: make(chan SessionRef, 1)}
		return c
	})
	create(f)
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "a"})
	f.started("a")
	f.until("applied ask", appliedIs("ask", 1))

	c.fail = errors.New("refused")
	f.must("session.update", setPermission("full", 1))
	<-c.set
	f.until("refusal reported", func(s *apppb.Session) bool {
		return s.GetApplied().GetError() == "refused"
	})
	s := f.session(sid)
	if a := s.GetApplied(); a.GetLevel() != "ask" || a.GetRevision() != s.GetPermissionRevision() {
		t.Fatalf("applied=%v, want level=ask revision=%d", a, s.GetPermissionRevision())
	}
	// A stale Applied() for the turn's starting revision must not clear the newer failure.
	applied(s, "ask", 1, nil)
	if a := s.GetApplied(); a.GetError() != "refused" || a.GetRevision() != 2 || a.GetLevel() != "ask" {
		t.Fatalf("stale applied overwrote failure: %v", a)
	}
	// Replaying an older permission revision remains strictly rejected.
	f.reject("stale", "session.update", setPermission("ask", 1))
	f.agent.release <- nil
	f.waitIdle(sid)

	// Next turn applies revision 2 and clears the mid-turn error.
	c.fail = nil
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "b"})
	f.started("b")
	f.until("applied full", appliedIs("full", 2))
	f.agent.release <- nil
	f.waitIdle(sid)
}

// When the agent changes level itself the session follows, rather than
// changing it back.
func TestAgentMovingLevelIsFollowed(t *testing.T) {
	var c *changingGate
	f := newFixtureWith(t, func(g *gate) Agent {
		c = &changingGate{gate: g, set: make(chan SessionRef, 1)}
		return c
	})
	create(f)
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "move"})
	f.started("move")
	f.until("moved", func(s *apppb.Session) bool {
		return s.GetPermission() == "full" && s.GetPermissionRevision() == 2 && appliedIs("full", 2)(s)
	})
	f.app.touch(sid) // look at the session again
	select {
	case s := <-c.set:
		t.Fatalf("changed back to %v", s)
	case <-time.After(50 * time.Millisecond):
	}
	f.agent.release <- nil
	f.waitIdle(sid)
}
