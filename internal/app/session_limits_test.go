package app

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/uri"
	"github.com/Bowl42/vandra/internal/apppb"
)

func (f *fixture) childRequest(parent, dir string) *apppb.CreateSession {
	return &apppb.CreateSession{Id: uri.NewID().String(), Parent: f.app.sessionURI(parent), Agent: "gate", Cwd: dir, Prompt: "work"}
}

func (f *fixture) childAtRest(parent, dir string) string {
	f.t.Helper()
	m := f.childRequest(parent, dir)
	f.must("session.create", m)
	f.started("work")
	f.agent.release <- nil
	f.waitIdle(m.Id)
	return m.Id
}

func TestDeepSessionChain(t *testing.T) {
	f := newFixture(t)
	create(f)
	dir := f.session(sid).Cwd
	id := sid
	for range 50 {
		id = f.childAtRest(id, dir)
	}
	leaf := f.session(id)
	if leaf.Depth != 50 || leaf.Permission != "ask" {
		t.Fatalf("leaf: %v", leaf)
	}
	m := f.childRequest(id, dir)
	m.Permission = "full"
	f.reject("forbidden", "session.create", m)
	root := f.session(sid)
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		all, err := f.app.descendants(tx, root)
		if err != nil {
			return err
		}
		if len(all) != 50 || all[49].Id != id || !f.app.startedBy(tx, leaf, f.app.sessionURI(sid)) || f.app.startedBy(tx, root, f.app.sessionURI(id)) {
			t.Errorf("wrong ancestry across %d descendants", len(all))
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.edit(id, func(s *apppb.Session) { s.Depth = ^uint32(0) })
	if got := f.session(f.childAtRest(id, dir)).Depth; got != ^uint32(0) {
		t.Fatalf("depth wrapped to %d", got)
	}
}

func TestSessionParentCycles(t *testing.T) {
	f := newFixture(t)
	create(f)
	dir := f.session(sid).Cwd
	child := f.childAtRest(sid, dir)
	for _, m := range []*apppb.CreateSession{{Agent: "gate", Cwd: dir}, {From: "gate:old"}, {From: "gate:old", Fork: true}, {Copy: child}} {
		m.Id, m.Parent, m.Prompt = sid, f.app.sessionURI(child), "work"
		f.reject("parent_cycle", "session.create", m)
	}
	self := f.childRequest(sid, dir)
	self.Id = sid
	f.reject("parent_cycle", "session.create", self)
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error { return f.app.writeParent(tx, sid, f.app.sessionURI(child)) }); err != nil {
		t.Fatal(err)
	}
	f.app.children.note(f.app.sessionURI(child), sid)
	f.reject("parent_cycle", "session.create", f.childRequest(child, dir))
	root := f.session(sid)
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		all, err := f.app.descendants(tx, root)
		if err != nil {
			return err
		}
		if len(all) != 1 || all[0].Id != child || f.app.startedBy(tx, root, f.app.sessionURI(child)) {
			t.Error("cycle repeated a row or granted control")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestListedDirectChildLimit(t *testing.T) {
	f := newFixture(t)
	f.app.SessionLimits.MaxChildren = 3
	create(f)
	dir := f.session(sid).Cwd
	first := f.childAtRest(sid, dir)
	f.childAtRest(first, dir)
	for range 2 {
		f.childAtRest(sid, dir)
	}
	next := f.childRequest(sid, dir)
	f.reject("child_limit", "session.create", next)
	f.must("session.archive", &apppb.ArchiveSession{SessionId: first})
	f.must("session.create", next)
	f.started("work")
	f.agent.release <- nil
	f.waitIdle(next.Id)
	f.reject("child_limit", "session.unarchive", &apppb.UnarchiveSession{SessionId: first})
	f.reject("child_limit", "session.send", &apppb.SendMessage{SessionId: first, Text: "back"})
	if !f.session(first).Unlisted {
		t.Fatal("rejected send reopened a child")
	}
}

func TestNodeActiveSessionLimit(t *testing.T) {
	f, _ := newMessagingFixture(t, func(a *App) { a.SessionLimits.MaxActive = 4 })
	dir := f.session(sidA).Cwd
	f.send(sidA, "hold")
	for range 3 {
		f.must("session.create", &apppb.CreateSession{Agent: "gate", Cwd: dir, Prompt: "hold"})
	}
	f.send(sidA, "queued")
	f.reject("node_active_limit", "session.send", &apppb.SendMessage{SessionId: sidB, Text: "wait"})
	f.reject("node_active_limit", "session.create", f.childRequest(sidA, dir))
	if len(f.rows(sessions)) != 5 || len(f.queue(sidB)) != 0 {
		t.Fatal("refused work was created or queued")
	}
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sidA})
	f.waitIdle(sidA)
	f.send(sidB, "hold")
	q := f.queue(sidA)
	if len(q) != 1 {
		t.Fatalf("paused queue: %v", q)
	}
	f.reject("node_active_limit", "queue.remove", &apppb.Unqueue{SessionId: sidA, Id: q[0].Id, Run: true})
}

func TestAgentStartHonorsConfiguredLimits(t *testing.T) {
	f, _ := newMessagingFixture(t, func(a *App) { a.SessionLimits = SessionLimits{MaxChildren: 1, MaxActive: 2} })
	child := f.startedChild("go", 4)
	f.waitIdle(child)
	f.send(sidA, `call session_create {"prompt":"extra"}`)
	f.waitIdle(sidA)
	if said := f.said(sidA); !strings.Contains(said, "refused (child_limit)") {
		t.Fatal(said)
	}
	f.send(sidB, "hold")
	f.send(sidA, `call session_create {"prompt":"extra","child":false}`)
	f.waitIdle(sidA)
	if said := f.said(sidA); !strings.Contains(said, "refused (node_active_limit)") {
		t.Fatal(said)
	}
	if len(f.rows(sessions)) != 3 {
		t.Fatal("agent left a refused child behind")
	}
}

func TestLastActiveSlotIsAtomic(t *testing.T) {
	f, _ := newMessagingFixture(t, func(a *App) { a.SessionLimits.MaxActive = 1 })
	results := make(chan error, 2)
	for _, id := range []string{sidA, sidB} {
		go func() { results <- f.do("session.send", &apppb.SendMessage{SessionId: id, Text: "hold"}) }()
	}
	var accepted int
	for range 2 {
		err := <-results
		var r *state.Rejection
		if err == nil {
			accepted++
		} else if !errors.As(err, &r) || r.Code != "node_active_limit" {
			t.Fatal(err)
		}
	}
	if accepted != 1 {
		t.Fatalf("accepted %d sessions", accepted)
	}
}

func TestSessionLimitsAfterRestart(t *testing.T) {
	f := newFixture(t)
	create(f)
	dir := f.session(sid).Cwd
	f.stop()
	child := f.childRequest(sid, dir)
	f.must("session.create", child)
	// Reopen before the pending turn has reached an agent.
	f.app = New(f.offered)
	f.app.SessionLimits = SessionLimits{MaxChildren: 1, MaxActive: 1}
	f.app.Scratch = f.t.TempDir()
	f.srv = openState(f.app, f.store)
	f.reject("child_limit", "session.create", f.childRequest(sid, dir))
	f.reject("node_active_limit", "session.create", &apppb.CreateSession{Agent: "gate", Prompt: "go"})
	entries, err := os.ReadDir(f.app.Scratch)
	if err != nil || len(entries) != 0 {
		t.Fatalf("refused create allocated scratch space: %v, %v", entries, err)
	}
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: child.Id})
	f.must("session.archive", &apppb.ArchiveSession{SessionId: child.Id})
	f.must("session.create", f.childRequest(sid, dir))
}

func TestLateReplyWaitsForActiveSlot(t *testing.T) {
	f := newFixture(t)
	f.app.SessionLimits.MaxActive = 1
	create(f)
	_, child := f.tempProject()
	f.must("session.send", &apppb.SendMessage{SessionId: child, Text: "working"})
	f.started("working")
	id := uri.NewID().String()
	in := &apppb.Inbound{Session: sid, From: &apppb.MessageParty{Uri: f.app.sessionURI(child)}, Kind: apppb.MessageKind_MESSAGE_KIND_REPLY, Text: "late result", Uri: f.app.messageURI(child, id), ReplyTo: f.app.messageURI(sid, uri.NewID().String())}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error { return f.app.hand(tx, id, in) }); err != nil {
		t.Fatal(err)
	}
	if f.session(sid).State != apppb.SessionState_SESSION_STATE_IDLE {
		t.Fatal("reply exceeded active limit")
	}
	f.agent.release <- nil
	f.waitIdle(child)
	f.started(envelope(in, false))
	f.agent.release <- nil
	f.waitIdle(sid)
}

func TestSessionCapacity(t *testing.T) {
	var auto SessionLimits
	small := auto.capacity(2, 8<<30)
	large := auto.capacity(16, 64<<30)
	constrained := auto.capacity(16, 2<<30)
	if small.MaxActive >= large.MaxActive || small.MaxChildren >= large.MaxChildren || constrained.MaxActive >= small.MaxActive || constrained.MaxChildren >= small.MaxChildren {
		t.Fatalf("capacity did not scale: small=%v large=%v constrained=%v", small, large, constrained)
	}
	if auto.capacity(1, 1).MaxActive == 0 || auto.capacity(1, 0).MaxActive == 0 {
		t.Fatal("small or unknown memory prevented all work")
	}
	huge := SessionLimits{MaxActive: ^uint(0), MaxChildren: ^uint(0)}
	if got := huge.capacity(1, 0); got.MaxActive != hardActive || got.MaxChildren != hardChildren || auto.capacity(4096, 1<<50) != got {
		t.Fatalf("unsafe capacity: %v", got)
	}
}
