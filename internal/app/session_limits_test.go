package app

import (
	"os"
	"strings"
	"testing"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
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
	f.must("session.archive", &apppb.ArchiveSession{SessionId: first, Cascade: true})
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
	// A full Node keeps a message for when a session ends.
	f.send(sidB, "hold")
	f.reject("node_active_limit", "session.create", f.childRequest(sidA, dir))
	if len(f.rows(sessions)) != 5 || len(f.queue(sidB)) != 1 || f.session(sidB).State != apppb.SessionState_SESSION_STATE_IDLE {
		t.Fatal("a full Node refused the message, created work or started it")
	}
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sidA})
	f.waitIdle(sidA)
	f.eventually("the waiting message starts in the freed slot", func() bool {
		return f.session(sidB).State == apppb.SessionState_SESSION_STATE_RUNNING && len(f.queue(sidB)) == 0
	})
	if src := f.turnRecord(sidB).GetTriggerSource(); src != apppb.TriggerSource_TRIGGER_SOURCE_USER {
		t.Fatalf("the waiting message started as %v", src)
	}
	q := f.queue(sidA)
	if len(q) != 1 {
		t.Fatalf("paused queue: %v", q)
	}
	// Running a paused message on a full Node waits for room too.
	f.must("queue.remove", &apppb.Unqueue{SessionId: sidA, Id: q[0].Id, Run: true})
	if s := f.session(sidA); s.State != apppb.SessionState_SESSION_STATE_IDLE || len(f.queue(sidA)) != 1 {
		t.Fatalf("a full Node ran the message: %v", s.State)
	}
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sidB})
	f.eventually("the run waits for the next freed slot", func() bool {
		return len(f.queue(sidA)) == 0
	})
}

// A message to an idle session whose queue a cancel paused starts once a
// slot frees, as it would have started at once with room.
func TestWaitingMessagePassesAPausedQueue(t *testing.T) {
	f, _ := newMessagingFixture(t, func(a *App) { a.SessionLimits.MaxActive = 1 })
	f.send(sidA, "hold")
	f.send(sidA, "paused")
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sidA})
	f.waitIdle(sidA)
	f.send(sidB, "hold")
	f.send(sidA, "new")
	if s := f.session(sidA); s.State != apppb.SessionState_SESSION_STATE_IDLE || len(f.queue(sidA)) != 2 {
		t.Fatalf("a full Node ran the message: %v", s.State)
	}
	f.must("turn.cancel", &apppb.CancelTurn{SessionId: sidB})
	f.eventually("the new message starts in the freed slot, then the paused one", func() bool {
		return len(f.queue(sidA)) == 0
	})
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
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	var running, waiting int
	for _, id := range []string{sidA, sidB} {
		if f.session(id).State == apppb.SessionState_SESSION_STATE_RUNNING {
			running++
		} else if len(f.queue(id)) == 1 {
			waiting++
		}
	}
	if running != 1 || waiting != 1 {
		t.Fatalf("%d sessions run and %d wait", running, waiting)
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

// A message waiting for a slot does not go ahead of a compaction it may
// not pass.
func TestWaitingMessageKeepsBehindCompaction(t *testing.T) {
	f, _ := newCompactFixture(t)
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		q, err := loadQueue(tx, sid)
		if err != nil {
			return err
		}
		q.index.WaitingForSlot = true
		compact := &apppb.QueuedMessage{Priority: "normal", Command: &apppb.QueuedCommand{Kind: &apppb.QueuedCommand_Compact{Compact: &apppb.CompactSession{SessionId: sid, Priority: "normal"}}}}
		if err := q.add(compact, false, false, testQueueRoom); err != nil {
			return err
		}
		s, err := loadSession(tx, sid)
		if err != nil {
			return err
		}
		_, err = f.app.waitForSlot(tx, s, &apppb.QueuedMessage{Text: "later"}, true)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if got := queueKinds(f.queue(sid)); got != "<compact>,later" {
		t.Fatal(got)
	}
}
