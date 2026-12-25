package app

import (
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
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
	f.reject(codeNotIdle, "session.archive", &apppb.ArchiveSession{SessionId: sid})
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
	dir := f.t.TempDir()
	// Create root parent at the lowest permission level ("ask").
	f.must("session.create", &apppb.CreateSession{
		Id:         sid,
		Agent:      "gate",
		Cwd:        dir,
		Permission: "ask",
	})
	parentURI := f.app.sessionURI(sid)

	// Parent without prompt is refused.
	f.reject("invalid", "session.create", &apppb.CreateSession{
		Agent:  "gate",
		Cwd:    dir,
		Parent: parentURI,
	})
	// Malformed parent URI is refused.
	f.reject("invalid", "session.create", &apppb.CreateSession{
		Agent:  "gate",
		Cwd:    dir,
		Parent: "not-a-uri",
		Prompt: "hi",
	})
	// Non-existent local parent is refused.
	f.reject("not_found", "session.create", &apppb.CreateSession{
		Agent:  "gate",
		Cwd:    dir,
		Parent: f.app.sessionURI("missingaaaaaaaaaaaaaaaaaaa"),
		Prompt: "hi",
	})
	// Parent on another Node is refused.
	net, _ := f.app.self()
	otherNode := uri.ID{9}
	otherNodeParent := uri.URI{Kind: uri.KindSession, Network: uri.Network(net), Node: otherNode, Session: uri.NewID()}.String()
	f.reject("unsupported", "session.create", &apppb.CreateSession{
		Agent:  "gate",
		Cwd:    dir,
		Parent: otherNodeParent,
		Prompt: "hi",
	})
	// Parent in another Network is refused.
	otherNetParent := uri.URI{Kind: uri.KindSession, Network: uri.Network{8}, Node: uri.ID{1}, Session: uri.NewID()}.String()
	f.reject("invalid", "session.create", &apppb.CreateSession{
		Agent:  "gate",
		Cwd:    dir,
		Parent: otherNetParent,
		Prompt: "hi",
	})
	// Permission riskier than parent's is refused.
	f.reject("forbidden", "session.create", &apppb.CreateSession{
		Agent:      "gate",
		Cwd:        dir,
		Parent:     parentURI,
		Permission: "full",
		Prompt:     "hi",
	})

	// Valid child at depth 1 inherits parent's cap and increments depth.
	f.must("session.create", &apppb.CreateSession{
		Id:     otherSid,
		Agent:  "gate",
		Cwd:    dir,
		Parent: parentURI,
		Prompt: "initial prompt",
	})
	child := f.session(otherSid)
	if child.GetParent() != parentURI || child.GetDepth() != 1 || child.GetPermission() != "ask" || !child.GetUserSent() {
		t.Fatalf("child = %+v, want parent=%q depth=1 permission=ask user_sent=true", child, parentURI)
	}
	f.started("initial prompt")
	f.agent.release <- nil
	f.waitIdle(otherSid)

	// Depth is recorded across successive starts.
	grandchildID := "grandchildaaaaaaaaaaaaaaaa"
	f.must("session.create", &apppb.CreateSession{
		Id:     grandchildID,
		Agent:  "gate",
		Cwd:    dir,
		Parent: f.app.sessionURI(otherSid),
		Prompt: "grandchild prompt",
	})
	if got := f.session(grandchildID).GetDepth(); got != 2 {
		t.Fatalf("grandchild depth = %d, want 2", got)
	}
	f.started("grandchild prompt")
	f.agent.release <- nil
	f.waitIdle(grandchildID)

	great := uri.NewID().String()
	f.must("session.create", &apppb.CreateSession{
		Id:     great,
		Agent:  "gate",
		Cwd:    dir,
		Parent: f.app.sessionURI(grandchildID),
		Prompt: "great grandchild",
	})
	f.started("great grandchild")
	f.agent.release <- nil
	f.waitIdle(great)
	if got := f.session(great); got.Depth != 3 || got.Permission != "ask" {
		t.Fatalf("great grandchild: %v", got)
	}
	f.reject("forbidden", "session.create", &apppb.CreateSession{Agent: "gate", Cwd: dir, Parent: f.app.sessionURI(great), Permission: "full", Prompt: "go"})
}

type unleveledAgent struct{ Agent }

func (unleveledAgent) Permissions() []*apppb.PermissionLevel { return nil }

// A parent whose agent declares no permission levels imposes no permission cap
// on child sessions created on leveled agents.
func TestSessionCreateWithUnleveledParentHasNoPermissionCap(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) {
		a.gens.register(Offered{ID: "plain", Name: "Plain", Agent: unleveledAgent{a.agent("gate")}}, "")
	})
	dir := f.t.TempDir()
	f.must("session.create", &apppb.CreateSession{
		Id:    sid,
		Agent: "plain",
		Cwd:   dir,
	})
	parentURI := f.app.sessionURI(sid)

	f.must("session.create", &apppb.CreateSession{
		Id:         otherSid,
		Agent:      "gate",
		Cwd:        dir,
		Parent:     parentURI,
		Permission: "full",
		Prompt:     "child of unleveled parent",
	})
	child := f.session(otherSid)
	if child.GetParent() != parentURI || child.GetDepth() != 1 || child.GetPermission() != "full" {
		t.Fatalf("child = %+v, want parent=%q depth=1 permission=full", child, parentURI)
	}
	f.started("child of unleveled parent")
	f.agent.release <- nil
	f.waitIdle(otherSid)
}

func TestChildSessionKeepsExitPrivacy(t *testing.T) {
	f := newFixture(t)
	dir := f.t.TempDir()
	sealed := "sealed"
	f.must("session.create", &apppb.CreateSession{Id: sid, Agent: "gate", Cwd: dir, ExitPrivacy: &sealed})
	parent := f.app.sessionURI(sid)
	const inherits = "inheritsaaaaaaaaaaaaaaaaaa"
	f.must("session.create", &apppb.CreateSession{Id: inherits, Agent: "gate", Cwd: dir, Parent: parent, Prompt: "hi"})
	if got := f.session(inherits).GetExitPrivacy(); got != sealed {
		t.Fatalf("child privacy %q", got)
	}
	for _, weaker := range []string{"", "private", "private-strict"} {
		f.reject("invalid", "session.create", &apppb.CreateSession{Agent: "gate", Cwd: dir, Parent: parent, Prompt: "hi", ExitPrivacy: &weaker})
	}
	stricter := "sealed-strict"
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Cwd: dir, Parent: parent, Prompt: "hi", ExitPrivacy: &stricter})
}
