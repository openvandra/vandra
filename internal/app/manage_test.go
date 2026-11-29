package app

import (
	"testing"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

func TestSessionsAreRenamed(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.rename", &apppb.RenameSession{SessionId: sid, Title: "Plant pears"})
	if got := f.session(sid).GetTitle(); got != "Plant pears" {
		t.Fatalf("title %q", got)
	}
	for _, bad := range []string{"", " padded", "two\nlines", string(make([]byte, 201))} {
		f.reject("invalid", "session.rename", &apppb.RenameSession{SessionId: sid, Title: bad})
	}
	f.reject("not_found", "session.rename", &apppb.RenameSession{SessionId: "otheraaaaaaaaaaaaaaaaaaaaa", Title: "x"})
	if got := f.session(sid).GetTitle(); got != "Plant pears" {
		t.Fatalf("title %q after refusals", got)
	}
}

func TestClosedSessionsAreListedAgainWhenSentTo(t *testing.T) {
	f := newFixture(t)
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: otherSid, Cwd: f.t.TempDir()})
	// Archived before the agent has a record of it too.
	f.must("session.archive", &apppb.ArchiveSession{SessionId: otherSid})
	if !f.session(otherSid).GetUnlisted() {
		t.Fatal("an unrecorded session was not archived")
	}
	withPast(f)
	f.must("session.create", &apppb.CreateSession{Id: sid, From: "gate:old"})
	f.must("session.send", send("one"))
	f.started("one")
	// Not while its turn runs.
	f.reject("running", "session.archive", &apppb.ArchiveSession{SessionId: sid})
	f.agent.release <- nil
	f.waitIdle(sid)
	f.must("session.archive", &apppb.ArchiveSession{SessionId: sid})
	if !f.session(sid).GetUnlisted() {
		t.Fatal("still listed")
	}
	f.must("session.send", send("two"))
	if f.session(sid).GetUnlisted() {
		t.Fatal("unlisted after a message")
	}
	f.started("two")
	f.agent.release <- nil
	f.waitIdle(sid)
}
