package app

import (
	"testing"

	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func TestSessionsAreRenamed(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, Title: proto.String("Plant pears")})
	if got := f.session(sid).GetTitle(); got != "Plant pears" {
		t.Fatalf("title %q", got)
	}
	for _, bad := range []string{"", " padded", "two\nlines", string(make([]byte, 201))} {
		f.reject("invalid", "session.update", &apppb.UpdateSession{SessionId: sid, Title: proto.String(bad)})
	}
	f.reject("not_found", "session.update", &apppb.UpdateSession{SessionId: "otheraaaaaaaaaaaaaaaaaaaaa", Title: proto.String("x")})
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

func TestSessionUnarchiveRestoresSession(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.must("session.archive", &apppb.ArchiveSession{SessionId: sid})
	if !f.session(sid).GetUnlisted() {
		t.Fatal("expected archived session to be unlisted")
	}
	f.must("session.unarchive", &apppb.UnarchiveSession{SessionId: sid})
	if f.session(sid).GetUnlisted() {
		t.Fatal("expected unarchived session to be listed again")
	}
	// Idempotent when already listed.
	f.must("session.unarchive", &apppb.UnarchiveSession{SessionId: sid})
	f.reject("not_found", "session.unarchive", &apppb.UnarchiveSession{SessionId: "otheraaaaaaaaaaaaaaaaaaaaa"})
}

func TestSessionCreateWithParentAndPrompt(t *testing.T) {
	f := newFixture(t)
	create(f)
	parentURI := f.app.sessionURI(sid)
	f.must("session.create", &apppb.CreateSession{
		Id:     otherSid,
		Agent:  "gate",
		Cwd:    f.t.TempDir(),
		Parent: parentURI,
		Prompt: "initial prompt",
	})
	if got := f.session(otherSid).GetParent(); got != parentURI {
		t.Fatalf("parent = %q, want %q", got, parentURI)
	}
	f.started("initial prompt")
	f.agent.release <- nil
	f.waitIdle(otherSid)
	f.reject("invalid", "session.create", &apppb.CreateSession{
		Agent:  "gate",
		Cwd:    f.t.TempDir(),
		Parent: "not-a-uri",
	})
}
