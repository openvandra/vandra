package app

import (
	"testing"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestSessionEdgeLifecycle(t *testing.T) {
	f := newFixture(t)
	dir, owner := f.tempProject()
	_, next := f.tempProject()
	_, other := f.tempProject()
	child := f.childAtRest(owner, dir)
	edge := func() []byte {
		t.Helper()
		row, ok, err := f.srv.Get(f.ctx, sessionEdges, parentKey(child))
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			return nil
		}
		return row.Data
	}
	check := func(target string) {
		t.Helper()
		var e apppb.SessionEdge
		if err := proto.Unmarshal(edge(), &e); err != nil || e.GetType() != apppb.SessionEdgeType_SESSION_EDGE_TYPE_PARENT || e.From != f.app.sessionURI(child) || e.To != target || e.CreatedMs <= 0 || e.CreatedBy == nil {
			t.Fatalf("bad edge: %v %v", &e, err)
		}
	}
	check(f.app.sessionURI(owner))
	move := func(parent string) { f.must("session.update", &apppb.UpdateSession{SessionId: child, Parent: &parent}) }
	move(f.app.sessionURI(next))
	check(f.app.sessionURI(next))
	before := string(edge())
	move(f.app.sessionURI(next))
	if string(edge()) != before {
		t.Fatal("no-op move rewrote edge attribution")
	}
	f.edit(child, func(s *apppb.Session) { s.Parent = f.app.sessionURI(owner) })
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, child)
		if err != nil {
			return err
		}
		if f.app.startedBy(tx, s, f.app.sessionURI(owner)) || !f.app.startedBy(tx, s, f.app.sessionURI(next)) {
			t.Error("projection granted control")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.stop()
	f.restart()
	if f.session(child).Parent != f.app.sessionURI(next) {
		t.Fatal("stale projection won over edge")
	}
	if row, ok, err := f.srv.Get(f.ctx, edgeState, "rejected/"+child); err != nil || !ok || string(row.Data) != f.app.sessionURI(owner) {
		t.Fatal("missing rollback audit for conflicting parent")
	}
	move("")
	if edge() != nil {
		t.Fatal("detached edge persisted")
	}
	// A different stale value, so the audit row proves a new write.
	f.edit(child, func(s *apppb.Session) { s.Parent = f.app.sessionURI(other) })
	f.stop()
	f.restart()
	if f.session(child).Parent != "" || edge() != nil {
		t.Fatal("detached edge returned")
	}
	if row, ok, err := f.srv.Get(f.ctx, edgeState, "rejected/"+child); err != nil || !ok || string(row.Data) != f.app.sessionURI(other) {
		t.Fatal("missing stale projection audit record")
	}
}

func TestLegacySessionEdgeImport(t *testing.T) {
	f := newFixture(t)
	_, root := f.tempProject()
	_, child := f.tempProject()
	_, leaf := f.tempProject()
	f.edit(child, func(s *apppb.Session) { s.Parent = f.app.sessionURI(root); s.Unlisted = true })
	f.edit(leaf, func(s *apppb.Session) { s.Parent = f.app.sessionURI(child) })
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error { return tx.Delete(edgeState, "imported") }); err != nil {
		t.Fatal(err)
	}
	f.stop()
	f.restart()
	if f.session(leaf).Depth != 2 || !f.session(child).Unlisted {
		t.Fatal("lost archived ancestry")
	}
	for _, id := range []string{child, leaf} {
		if _, ok, err := f.srv.Get(f.ctx, sessionEdges, parentKey(id)); err != nil || !ok {
			t.Fatalf("missing imported edge: %v", err)
		}
	}
}

func TestLegacyInvalidEdgesGrantNoControl(t *testing.T) {
	f := newFixture(t)
	_, a := f.tempProject()
	_, b := f.tempProject()
	_, other := f.tempProject()
	net, _ := f.app.self()
	remote := uri.URI{Kind: uri.KindSession, Network: uri.Network(net), Node: uri.ID{8}, Session: uri.NewID()}.String()
	links := map[string]string{a: f.app.sessionURI(b), b: f.app.sessionURI(a), other: remote}
	for id, parent := range links {
		f.edit(id, func(s *apppb.Session) { s.Parent = parent })
	}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		if err := tx.Put(sessions, uri.NewID().String(), []byte{0xff}); err != nil {
			return err
		}
		return tx.Delete(edgeState, "imported")
	}); err != nil {
		t.Fatal(err)
	}
	f.stop()
	f.restart()
	for id, parent := range links {
		row, ok, err := f.srv.Get(f.ctx, edgeState, "rejected/"+id)
		if err != nil || !ok || string(row.Data) != parent || f.session(id).Parent != "" {
			t.Fatalf("invalid link: %v %v", ok, err)
		}
	}
}

func TestEdgeAttributesAgentStart(t *testing.T) {
	f, _ := newMessagingFixture(t)
	child := f.startedChild("work", 4)
	row, ok, err := f.srv.Get(f.ctx, sessionEdges, parentKey(child))
	var edge apppb.SessionEdge
	if err != nil || !ok || proto.Unmarshal(row.Data, &edge) != nil || edge.CreatedBy.GetSession() != f.app.sessionURI(sidA) {
		t.Fatalf("missing creator: %v %v", err, &edge)
	}
}

func TestInvalidStoredParentDoesNotPreventStartup(t *testing.T) {
	f := newFixture(t)
	dir, owner := f.tempProject()
	child := f.childAtRest(owner, dir)
	other := f.childAtRest(owner, dir)
	mismatch, err := proto.Marshal(&apppb.SessionEdge{From: f.app.sessionURI(child), To: f.app.sessionURI(owner), Type: parentType})
	if err != nil {
		t.Fatal(err)
	}
	bad := map[string][]byte{child: {0xff}, other: mismatch}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		for id, b := range bad {
			if err := tx.Put(sessionEdges, parentKey(id), b); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_, at := f.feed(nil)
	f.stop()
	f.restart()
	events, _ := f.feed(&at.Cursor)
	cleared := map[string]bool{}
	for _, event := range events {
		if update := event.GetSessionUpdated(); update != nil && update.Parent == "" && len(update.Fields) == 1 && update.Fields[0] == "parent" {
			cleared[event.Session] = true
		}
	}
	if !cleared[child] || !cleared[other] {
		t.Fatalf("missing repair events: %v", events)
	}
	for id, b := range bad {
		row, ok, err := f.srv.Get(f.ctx, edgeState, "rejected/"+id)
		if err != nil || !ok || string(row.Data) != string(b) || f.session(id).Parent != "" || f.session(id).Depth != 0 {
			t.Fatalf("bad edge not isolated: %v %v", ok, err)
		}
		if _, ok, err := f.srv.Get(f.ctx, sessionEdges, parentKey(id)); err != nil || ok {
			t.Fatalf("edge retained: %v %v", ok, err)
		}
	}
}
