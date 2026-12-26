package app

import (
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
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
	f.must("session.archive", &apppb.ArchiveSession{SessionId: root, Cascade: true})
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

func TestMovePermissionLevels(t *testing.T) {
	levels := []string{"read", "ask", "edit", "full", dangerous}
	for i, ownerLevel := range levels {
		for j, movedLevel := range levels {
			t.Run(ownerLevel+"/"+movedLevel, func(t *testing.T) {
				f := newFixtureWith(t, func(g *gate) Agent {
					return levelled{Agent: g, levels: []*apppb.PermissionLevel{
						{Id: "read", Risk: apppb.PermissionRisk_PERMISSION_RISK_READ_ONLY},
						{Id: "ask", Risk: apppb.PermissionRisk_PERMISSION_RISK_ASK},
						{Id: "edit", Risk: apppb.PermissionRisk_PERMISSION_RISK_AUTO_EDIT},
						{Id: "full", Risk: apppb.PermissionRisk_PERMISSION_RISK_FULL},
					}}
				})
				_, root := f.tempProject()
				_, owner := f.tempProject()
				f.edit(owner, func(s *apppb.Session) { s.Permission = ownerLevel })
				f.edit(root, func(s *apppb.Session) { s.Permission = movedLevel })
				parent := f.app.sessionURI(owner)
				move := &apppb.UpdateSession{SessionId: root, Parent: &parent}
				if j > i {
					f.reject("forbidden", "session.update", move)
					return
				}
				f.must("session.update", move)
				if s := f.session(root); s.Parent != parent || s.Permission != movedLevel {
					t.Fatalf("moved session: %v", s)
				}
			})
		}
	}
}

func TestMoveChecksDeepDescendant(t *testing.T) {
	f := newFixture(t)
	dir, root := f.tempProject()
	_, owner := f.tempProject()
	child := f.childAtRest(root, dir)
	leaf := f.childAtRest(child, dir)
	f.edit(leaf, func(s *apppb.Session) { s.Permission = dangerous })
	f.edit(owner, func(s *apppb.Session) { s.Permission = "full" })
	parent := f.app.sessionURI(owner)
	move := &apppb.UpdateSession{SessionId: root, Parent: &parent}
	f.reject("forbidden", "session.update", move)
	if f.session(root).Parent != "" || f.session(child).Depth != 1 || f.session(leaf).Depth != 2 {
		t.Fatal("rejected move changed ownership or depth")
	}
	f.edit(owner, func(s *apppb.Session) { s.Permission = dangerous })
	f.must("session.update", move)
	if f.session(root).Parent != parent || f.session(child).Depth != 2 || f.session(leaf).Depth != 3 {
		t.Fatal("move did not transfer the whole subtree")
	}
}
