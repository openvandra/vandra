package app_test

import (
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

// archived marks the shared session archived.
func (f shareFixture) archived(t *testing.T) {
	t.Helper()
	s := &apppb.Session{}
	must(t, f.Get(f.ctx, "sessions", sessionID, s))
	s.Unlisted = true
	must(t, f.Put(f.ctx, "sessions", sessionID, s))
}

// A guest wakes no archived session: running a queued message is refused
// as archived, and so is a message held for review, before it is held.
// The person running it on a device lists the session again.
func TestAGuestCannotWakeAnArchivedSession(t *testing.T) {
	f, manager := managed(t)
	f.archived(t)
	refused(t, "archived", f.command(manager, "queue.remove", &apppb.Unqueue{SessionId: sessionID, Id: 2, Run: true}))
	s := &apppb.Session{}
	must(t, f.Get(f.ctx, "sessions", sessionID, s))
	if !s.GetUnlisted() || s.GetState() != apppb.SessionState_SESSION_STATE_IDLE || f.starting(t) != nil {
		t.Fatalf("a refused run woke it: unlisted %v, %v", s.GetUnlisted(), s.GetState())
	}
	must(t, f.command(member, "queue.remove", &apppb.Unqueue{SessionId: sessionID, Id: 2, Run: true}))
	must(t, f.Get(f.ctx, "sessions", sessionID, s))
	if s.GetUnlisted() {
		t.Fatal("the person's run left it archived")
	}

	q := whole(apppb.ShareLevel_SHARE_LEVEL_MESSAGE)
	q.Review = true
	q.ExpiresMs = time.Now().Add(time.Hour).UnixMilli()
	_, reviewed := f.invite(t, q)
	f.archived(t)
	refused(t, "archived", f.command(reviewed, "session.send", &apppb.SendMessage{Text: "held"}))
	if rows := liveRows(f.rows(t, "reviews")); len(rows) != 0 {
		t.Fatalf("held %d messages for review", len(rows))
	}
}

// A guest is told a session is archived before that its agent is gone.
func TestAGuestIsToldArchivedFirst(t *testing.T) {
	f := sharing(t)
	_, p := f.invite(t, whole(apppb.ShareLevel_SHARE_LEVEL_MESSAGE))
	s := &apppb.Session{}
	must(t, f.Get(f.ctx, "sessions", sessionID, s))
	s.Unlisted, s.Agent = true, "gone"
	must(t, f.Put(f.ctx, "sessions", sessionID, s))
	refused(t, "archived", f.command(p, "session.send", &apppb.SendMessage{Text: "hello"}))
}
