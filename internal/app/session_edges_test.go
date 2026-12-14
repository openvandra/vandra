package app

import (
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"testing"
)

func TestSessionEdgeLifecycle(t *testing.T) {
	f := newFixture(t)
	dir, owner := f.tempProject()
	_, next := f.tempProject()
	child := f.childAtRest(owner, dir)
	edge := func() []byte {
		t.Helper()
		row, ok, err := f.srv.Get(f.ctx, "session-edges", "parent/"+child)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			return nil
		}
		return row.Data
	}
	if edge() == nil {
		t.Fatal("no durable parent edge after create")
	}
	move := func(parent string) { f.must("session.update", &apppb.UpdateSession{SessionId: child, Parent: &parent}) }
	before := string(edge())
	move(f.app.sessionURI(next))
	if string(edge()) == before {
		t.Fatal("move did not replace edge")
	}
	f.edit(child, func(s *apppb.Session) { s.Parent = f.app.sessionURI(owner) })
	f.stop()
	f.restart()
	if f.session(child).Parent != f.app.sessionURI(next) {
		t.Fatal("stale projection won over edge")
	}
	move("")
	if edge() != nil {
		t.Fatal("detached edge persisted")
	}
	f.edit(child, func(s *apppb.Session) { s.Parent = f.app.sessionURI(owner) })
	f.stop()
	f.restart()
	if f.session(child).Parent != "" || edge() != nil {
		t.Fatal("detached edge returned")
	}
}

func TestLegacySessionEdgeImport(t *testing.T) {
	f := newFixture(t)
	_, root := f.tempProject()
	_, child := f.tempProject()
	_, leaf := f.tempProject()
	f.edit(child, func(s *apppb.Session) { s.Parent = f.app.sessionURI(root); s.Unlisted = true })
	f.edit(leaf, func(s *apppb.Session) { s.Parent = f.app.sessionURI(child) })
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error { return tx.Delete("session-edge-state", "imported") }); err != nil {
		t.Fatal(err)
	}
	f.stop()
	f.restart()
	if f.session(leaf).Depth != 2 || !f.session(child).Unlisted {
		t.Fatal("lost archived ancestry")
	}
	for _, id := range []string{child, leaf} {
		if _, ok, err := f.srv.Get(f.ctx, "session-edges", "parent/"+id); err != nil || !ok {
			t.Fatalf("missing imported edge: %v", err)
		}
	}
}
