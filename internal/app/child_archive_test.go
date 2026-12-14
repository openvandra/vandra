package app

import (
	"testing"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/uri"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// later is a moment past the quiet bound for anything the tests did.
func later() time.Time { return time.Now().Add(childQuiet + time.Minute) }

func (f *fixture) sweep(now time.Time) {
	f.t.Helper()
	if _, _, err := f.app.archiveQuietChildren(f.ctx, now); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) edit(id string, change func(*apppb.Session)) {
	f.t.Helper()
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, id)
		if err != nil {
			return err
		}
		change(s)
		return saveSession(tx, s)
	}); err != nil {
		f.t.Fatal(err)
	}
}

// A child left at rest past the bound is archived; sessions no session
// started are never touched, however long they rest.
func TestQuietChildArchived(t *testing.T) {
	f, _ := newMessagingFixture(t)
	child := f.startedChild("review", 4)
	f.waitIdle(child)
	f.sweep(time.Now())
	if f.session(child).GetUnlisted() {
		t.Fatal("archived before the bound")
	}
	f.sweep(later())
	if !f.session(child).GetUnlisted() {
		t.Fatal("a quiet child stayed listed")
	}
	if f.session(sidA).GetUnlisted() || f.session(sidB).GetUnlisted() {
		t.Fatal("a session without a parent was archived")
	}
}

// A child the user wrote in is the user's too: it stays.
func TestChildUserWroteInKept(t *testing.T) {
	f, _ := newMessagingFixture(t)
	child := f.startedChild("review", 4)
	f.waitIdle(child)
	f.send(child, "and this")
	f.waitIdle(child)
	f.sweep(later())
	if f.session(child).GetUnlisted() {
		t.Fatal("a child the user wrote in was archived")
	}
}

// A child at work, or with an ask, a background task or a subagent still
// under way, stays.
func TestBusyChildKept(t *testing.T) {
	f, c := newMessagingFixture(t)
	working := f.startedChild("hold", 0)
	for f.session(working).GetState() == apppb.SessionState_SESSION_STATE_IDLE {
	}
	f.waitIdle(sidA)
	asking := f.startedChild("review", 4)
	tasked := f.startedChild("review", 4)
	delegating := f.startedChild("review", 4)
	for _, id := range []string{asking, tasked, delegating} {
		f.waitIdle(id)
	}
	f.edit(asking, func(s *apppb.Session) {
		s.Asks = []*apppb.Ask{{Message: "m", Status: apppb.MessageStatus_MESSAGE_STATUS_DELIVERED}}
	})
	f.edit(tasked, func(s *apppb.Session) { s.Background = []*apppb.BackgroundTask{{Task: "t", Call: "c"}} })
	f.edit(delegating, func(s *apppb.Session) {
		s.Subagents = []*apppb.Subagent{{Call: "c", State: apppb.SubagentState_SUBAGENT_STATE_RUNNING}}
	})
	f.sweep(later())
	for _, id := range []string{working, asking, tasked, delegating} {
		if f.session(id).GetUnlisted() {
			t.Fatalf("busy child %s was archived", id)
		}
	}
	close(c.hold)
	f.waitIdle(working)
}

// madeChild makes a session at rest as one parent started, and returns
// its id.
func (f *fixture) madeChild(parent string) string {
	f.t.Helper()
	id := uri.NewID().String()
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: id, Title: "child", Cwd: f.t.TempDir()})
	p := f.app.sessionURI(parent)
	f.must("session.update", &apppb.UpdateSession{SessionId: id, Parent: &p})
	return id
}

// Archiving a quiet child by itself leaves what it started to be judged
// on its own.
func TestQuietChildLeavesProtectedDescendant(t *testing.T) {
	f, _ := newMessagingFixture(t)
	child := f.madeChild(sidA)
	grandchild := f.madeChild(child)
	f.edit(grandchild, func(s *apppb.Session) { s.UserSent = proto.Bool(true) })
	f.sweep(later())
	if !f.session(child).GetUnlisted() {
		t.Fatal("the quiet child stayed listed")
	}
	if f.session(grandchild).GetUnlisted() {
		t.Fatal("a grandchild the user wrote in was archived with it")
	}
}

// A session made before the Node kept whether the user wrote in it may
// have been written in: it stays.
func TestLegacyChildKept(t *testing.T) {
	f, _ := newMessagingFixture(t)
	child := f.madeChild(sidA)
	f.edit(child, func(s *apppb.Session) { s.UserSent = nil })
	f.sweep(later())
	if f.session(child).GetUnlisted() {
		t.Fatal("a session of unknown origin was archived")
	}
}

// Children that look quiet but turn out not to be hold back none after
// them.
func TestRejectedChildrenBlockNone(t *testing.T) {
	// The first sweep's worth of candidates and one more must all fit.
	f, _ := newMessagingFixture(t, func(a *App) { a.SessionLimits.MaxChildren = childSweepMost + 1 })
	for range childSweepMost {
		// A turn whose end the Node has no record of.
		id := f.madeChild(sidA)
		f.edit(id, func(s *apppb.Session) { s.Turns = 9 })
	}
	quiet := f.madeChild(sidA)
	f.sweep(later())
	if !f.session(quiet).GetUnlisted() {
		t.Fatal("a quiet child was held back by others")
	}
}

// Editing a message another session queued is writing in the session.
func TestEditingQueuedMarksUserSent(t *testing.T) {
	f, c := newMessagingFixture(t)
	child := f.startedChild("hold", 0)
	for f.session(child).GetState() == apppb.SessionState_SESSION_STATE_IDLE {
	}
	f.waitIdle(sidA)
	f.call(sidA, "message_send", map[string]any{"to": f.app.sessionURI(child), "text": "next"})
	var queued int64
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		q, err := loadQueue(tx, child)
		if err == nil && len(q.index.GetOrder()) > 0 {
			queued = q.index.GetOrder()[0]
		}
		return err
	}); err != nil || queued == 0 {
		t.Fatal("nothing queued", err)
	}
	if f.session(child).GetUserSent() {
		t.Fatal("marked before the user wrote")
	}
	f.must("queue.edit", &apppb.EditQueued{SessionId: child, Id: queued, Text: "next, edited"})
	if !f.session(child).GetUserSent() {
		t.Fatal("an edit of a queued message did not mark it")
	}
	close(c.hold)
	f.waitIdle(child)
}

// A sweep reads a bounded number of sessions, however many it passes
// over, and later sweeps go on to those after them.
func TestSweepReadsBounded(t *testing.T) {
	f, _ := newMessagingFixture(t)
	for range childSweepRows + 8 {
		f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: uri.NewID().String(), Title: "root", Cwd: f.t.TempDir()})
	}
	child := f.madeChild(sidA)
	f.app.childSweep.Lock()
	f.app.childSweep.after = 0
	f.app.childSweep.Unlock()
	for pass := 0; !f.session(child).GetUnlisted(); pass++ {
		if pass == 4 {
			t.Fatal("the child was never reached")
		}
		_, read, err := f.app.archiveQuietChildren(f.ctx, later())
		if err != nil {
			t.Fatal(err)
		}
		if read > childSweepRows {
			t.Fatalf("a sweep read %d sessions", read)
		}
		if pass == 0 && f.session(child).GetUnlisted() {
			t.Fatal("the first sweep read past its bound")
		}
	}
}

// A session left archived while it runs, as one recovered may be, is
// listed again when another session asks it something.
func TestRunningArchivedAskedIsListed(t *testing.T) {
	f, _ := newMessagingFixture(t)
	// Keep B running so its reply cannot start another turn in A before
	// call reads A's tool result.
	f.send(sidB, "hold")
	f.edit(sidB, func(s *apppb.Session) {
		s.Unlisted = true
	})
	f.call(sidA, "message_send", map[string]any{"reply": true, "to": f.app.sessionURI(sidB), "text": "later?", "wait_seconds": 0})
	if f.session(sidB).GetUnlisted() {
		t.Fatal("an asked session stayed archived")
	}
}
