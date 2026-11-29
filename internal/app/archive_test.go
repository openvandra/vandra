package app

import (
	"strings"
	"testing"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"github.com/Bowl42/vandra/internal/app/internal/uri"
)

// startedChild starts a child of sidA on prompt and returns its id.
func (f *fixture) startedChild(prompt string, wait int) string {
	f.t.Helper()
	got := f.call(sidA, "session_start", map[string]any{"prompt": prompt, "wait_seconds": wait})
	p, err := uri.Parse(got["session"].(string))
	if err != nil {
		f.t.Fatal(err)
	}
	return p.Session.String()
}

// recorded gives sessions the agent's record that archiving needs.
func (f *fixture) recorded(ids ...string) {
	f.t.Helper()
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		for _, id := range ids {
			s, err := loadSession(tx, id)
			if err != nil {
				return err
			}
			s.Native = "n-" + id
			if err := saveSession(tx, s); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		f.t.Fatal(err)
	}
}

// A session archives those it started at once, and others only as the
// user lets it.
func TestArchiveOnlyWhatYouStarted(t *testing.T) {
	f, _ := newMessagingFixture(t)
	child := f.startedChild("review", 4)
	f.waitIdle(child)
	f.recorded(child)
	ref := f.app.sessionURI(child)
	if _, said := f.consent(sidB, `call session_archive {"session":"`+ref+`"}`, consentDeny); !strings.Contains(said, "refused (declined)") {
		t.Fatalf("B said %q", said)
	}
	if f.session(child).GetUnlisted() {
		t.Fatal("a declined archive archived it")
	}
	if got := f.call(sidA, "session_archive", map[string]any{"session": ref}); got["status"] != "archived" {
		t.Fatalf("archive: %v", got)
	}
	if !f.session(child).GetUnlisted() {
		t.Fatal("not archived")
	}
}

// Archiving a session archives those it started that are at rest; one at
// work stays listed.
func TestArchivingTakesWhatASessionStarted(t *testing.T) {
	f, _ := newMessagingFixture(t)
	done := f.startedChild("review", 4)
	f.waitIdle(done)
	working := f.startedChild("hold", 0)
	for f.session(working).GetState() == apppb.SessionState_SESSION_STATE_IDLE {
	}
	f.waitIdle(sidA)
	f.recorded(sidA, done, working)
	f.must("session.archive", &apppb.ArchiveSession{SessionId: sidA})
	if !f.session(sidA).GetUnlisted() || !f.session(done).GetUnlisted() {
		t.Fatal("not archived with what it started")
	}
	if f.session(working).GetUnlisted() {
		t.Fatal("a working child was archived")
	}
	if f.session(sidB).GetUnlisted() {
		t.Fatal("another session was archived")
	}
}

// An archived child asked a turn by another session is listed again.
func TestArchivedChildAskedIsListed(t *testing.T) {
	f, _ := newMessagingFixture(t)
	child := f.startedChild("review", 4)
	f.waitIdle(child)
	f.must("session.archive", &apppb.ArchiveSession{SessionId: child})
	f.call(sidA, "session_send", map[string]any{"reply": true, "to": f.app.sessionURI(child), "text": "again", "wait_seconds": 4})
	if f.session(child).GetUnlisted() {
		t.Fatal("an asked child stayed archived")
	}
}
