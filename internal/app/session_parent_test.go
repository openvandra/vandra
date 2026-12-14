package app

import (
	"strings"
	"testing"

	"github.com/Bowl42/vandra/internal/app/internal/uri"
	"github.com/Bowl42/vandra/internal/apppb"
)

func TestMoveSessionBoundaries(t *testing.T) {
	f := newFixture(t)
	dir, root := f.tempProject()
	_, other := f.tempProject()
	child := f.childAtRest(root, dir)
	leaf := f.childAtRest(child, dir)
	move := func(id, parent string) *apppb.UpdateSession {
		return &apppb.UpdateSession{SessionId: id, Parent: &parent}
	}
	f.reject("parent_cycle", "session.update", move(root, f.app.sessionURI(leaf)))
	f.reject("parent_cycle", "session.update", move(child, f.app.sessionURI(child)))
	net, _ := f.app.self()
	remote := uri.URI{Kind: uri.KindSession, Network: uri.Network(net), Node: uri.ID{9}, Session: uri.NewID()}.String()
	f.reject("unsupported", "session.update", move(child, remote))
	f.app.SessionLimits.MaxChildren = 1
	f.reject("child_limit", "session.update", move(other, f.app.sessionURI(root)))
	f.edit(other, func(s *apppb.Session) { s.Permission = "full" })
	f.reject("forbidden", "session.update", move(other, f.app.sessionURI(leaf)))
	if f.session(other).Parent != "" || f.session(child).Parent != f.app.sessionURI(root) {
		t.Fatal("rejected move changed ownership")
	}
	_, at := f.feed(nil)
	parent := f.app.sessionURI(other)
	f.must("session.update", move(child, parent))
	events, _ := f.feed(&at.Cursor)
	if len(events) != 1 || events[0].GetSessionUpdated().GetParent() != parent || strings.Join(events[0].GetSessionUpdated().GetFields(), ",") != "parent" {
		t.Fatalf("events: %v", events)
	}
	f.childAtRest(root, dir)
	f.reject("child_limit", "session.update", move(root, parent))
	f.must("session.archive", &apppb.ArchiveSession{SessionId: root})
	if f.session(leaf).Unlisted {
		t.Fatal("the old owner archived the moved subtree")
	}
}

func TestAgentMovesOnlyWithinItsTree(t *testing.T) {
	f, _ := newMessagingFixture(t)
	start := func() string {
		return f.call(sidA, "session_create", map[string]any{"prompt": "go", "wait_seconds": 4})["session"].(string)
	}
	child, parent := start(), start()
	f.send(sidA, `call session_update {"session":"`+child+`","parent":"`+f.app.sessionURI(sidB)+`"}`)
	f.waitIdle(sidA)
	if said := f.said(sidA); !strings.Contains(said, "refused (forbidden)") {
		t.Fatal(said)
	}
	got := f.call(sidA, "session_update", map[string]any{"session": child, "parent": parent})
	if got["parent"] != parent {
		t.Fatal(got)
	}
}

func TestMoveRefusesRiskierDescendant(t *testing.T) {
	f := newFixture(t)
	dir, root := f.tempProject()
	_, owner := f.tempProject()
	leaf := f.childAtRest(root, dir)
	f.edit(leaf, func(s *apppb.Session) { s.Permission = "full" })
	parent := f.app.sessionURI(owner)
	f.reject("forbidden", "session.update", &apppb.UpdateSession{SessionId: root, Parent: &parent})
	if f.session(root).Parent != "" || f.session(leaf).Depth != 1 {
		t.Fatal("rejected move transferred control")
	}
}
