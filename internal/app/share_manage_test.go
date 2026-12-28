package app_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/app/fakeagent"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

const otherSessionID = "sessionbbbbbbbbbbbbbbbbbbb"
const providerID = "provideraaaaaaaaaaaaaaaaaa"

type providedFake struct{ fakeagent.Agent }

func (providedFake) ProviderDialects() []string { return []string{"openai.responses"} }
func (providedFake) ClaudeAccount() bool        { return false }

func TestManageGuestCannotChangeProjectMemory(t *testing.T) {
	f, guest := managed(t)
	refused(t, "forbidden", f.command(guest, "session.update", &apppb.UpdateSession{ClaudeAutoMemory: proto.String("on")}))
}

func managed(t *testing.T) (shareFixture, keywire.Peer) {
	t.Helper()
	f := sharing(t)
	models, err := f.agent.Models(f.ctx)
	must(t, err)
	f.ConfigureAgent(providedFake{f.agent}, models)
	f.App.Secrets = t.TempDir()
	must(t, os.WriteFile(filepath.Join(f.App.Secrets, providerID), []byte("synthetic-secret"), 0o600))
	must(t, f.Put(f.ctx, "providers", providerID, &apppb.Provider{Id: providerID, Name: "Synthetic provider", Kind: apppb.ProviderKind_PROVIDER_KIND_ENDPOINT,
		Target:   &apppb.ProviderTarget{Target: &apppb.ProviderTarget_Manual{Manual: &apppb.ManualTarget{BaseUrl: "https://model.example.test/v1", Mode: apppb.BaseMode_BASE_MODE_CHECKED}}},
		Dialects: []string{"openai.responses"}, KeyHint: "synthetic", Models: map[string]*apppb.ModelIds{"openai.responses": {Ids: []string{"configured-model"}}}}))
	must(t, f.Put(f.ctx, "agents", "fake", &apppb.Agent{Id: "fake", Name: "Fake", Permissions: f.agent.Permissions(), Models: models, ProviderDialects: []string{"openai.responses"}, Resume: "fake --resume {id}", Account: &apppb.AgentAccount{Label: "Synthetic account", Email: "gardener@example.invalid"}, Compact: true}))
	s := &apppb.Session{}
	must(t, f.Get(f.ctx, "sessions", sessionID, s))
	s.Native = sessionID
	must(t, f.Put(f.ctx, "sessions", sessionID, s))
	must(t, f.Enqueue(f.ctx, sessionID, &apppb.QueuedMessage{Text: "owner queued", ViaToken: &apppb.TokenSender{Id: "0011223344556677", Name: "owner's agent"}}, &apppb.QueuedMessage{Text: "another guest", Guest: &apppb.Guest{Share: bytes.Repeat([]byte{4}, 16), Device: bytes.Repeat([]byte{8}, 32)}}))
	other := proto.CloneOf(s)
	other.Id = otherSessionID
	other.Title = "Private session"
	other.Cwd = t.TempDir()
	must(t, f.Put(f.ctx, "sessions", otherSessionID, other))
	writeTranscript(t, f, "{\"id\":\"u1\",\"role\":\"user\",\"text\":\"synthetic\"}\n")
	q := whole(apppb.ShareLevel_SHARE_LEVEL_MANAGE)
	q.ExpiresMs = time.Now().Add(time.Hour).UnixMilli()
	_, p := f.invite(t, q)
	return f, p
}

func manageCommands() []struct {
	name    string
	payload proto.Message
} {
	return []struct {
		name    string
		payload proto.Message
	}{
		{"session.update", &apppb.UpdateSession{SessionId: sessionID, Provider: proto.String(""), Model: proto.String("claude-opus-5-5"), Effort: proto.String("high")}},
		{"session.update", &apppb.UpdateSession{SessionId: sessionID, Provider: proto.String(providerID), Model: proto.String("configured-model"), Effort: proto.String("")}},
		{"session.update", &apppb.UpdateSession{SessionId: sessionID, Permission: proto.String("ask")}},
		{"session.update", &apppb.UpdateSession{SessionId: sessionID, Title: proto.String("Managed title")}},
		{"queue.edit", &apppb.EditQueued{SessionId: sessionID, Id: 1, Text: "edited by manager"}},
		{"queue.remove", &apppb.Unqueue{SessionId: sessionID, Id: 2}},
		{"session.compact", &apppb.CompactSession{SessionId: sessionID}},
		{"session.archive", &apppb.ArchiveSession{SessionId: sessionID}},
	}
}

func (f shareFixture) query(peer keywire.Peer, name string, m proto.Message) ([]byte, error) {
	return f.Query(f.ctx, peer, name, m)
}

func TestManageCommandsAffectOnlyTheirShareSession(t *testing.T) {
	f, p := managed(t)
	before := &apppb.Session{}
	must(t, f.Get(f.ctx, "sessions", otherSessionID, before))
	// Naming a session the share does not cover is refused.
	for _, command := range manageCommands() {
		named := proto.Clone(command.payload)
		named.ProtoReflect().Set(named.ProtoReflect().Descriptor().Fields().ByName("session_id"), protoreflect.ValueOfString(otherSessionID))
		refused(t, "forbidden", f.command(p, command.name, named))
	}
	reasons := map[string]bool{}
	for _, command := range manageCommands() {
		if command.name == "session.compact" {
			// Leave no queued work for the completed compaction to start.
			must(t, f.command(p, "queue.remove", &apppb.Unqueue{Id: 1}))
		}
		must(t, f.command(p, command.name, command.payload))
		s := &apppb.Session{}
		must(t, f.Get(f.ctx, "sessions", sessionID, s))
		switch command.name {
		case "session.update":
			q := command.payload.(*apppb.UpdateSession)
			if q.Model != nil && (s.GetProvider() != q.GetProvider() || s.GetModel() != q.GetModel() || s.GetEffort() != q.GetEffort()) {
				t.Fatal("model did not change")
			}
			if q.Permission != nil && (s.GetPermission() != "ask" || s.GetPermissionRevision() != 1) {
				t.Fatal("permission did not change")
			}
			if q.Title != nil && s.GetTitle() != "Managed title" {
				t.Fatal("title did not change")
			}
		case "queue.edit":
			if f.queue(t)[0].GetText() != "edited by manager" {
				t.Fatal("owner queue not editable")
			}
		case "queue.remove":
			if len(f.queue(t)) != 1 || f.queue(t)[0].GetId() != 1 {
				t.Fatal("foreign queue not removed")
			}
		case "session.compact":
			if f.starting(t).GetCommand().GetCompact() == nil {
				t.Fatal("compaction not scheduled")
			}
			must(t, f.Step(f.ctx, sessionID))
			f.Wait()
		case "session.archive":
			if !s.GetUnlisted() {
				t.Fatal("session not closed")
			}
		}
		after := &apppb.Session{}
		must(t, f.Get(f.ctx, "sessions", otherSessionID, after))
		if !proto.Equal(before, after) {
			t.Fatalf("%s changed another session", command.name)
		}
	}
	for _, row := range liveRows(f.rows(t, "audit")) {
		e := &apppb.AuditEvent{}
		must(t, proto.Unmarshal(row.Data, e))
		if e.GetKind() == apppb.AuditKind_AUDIT_KIND_GUEST_CHANGED {
			reasons[e.GetReason()] = true
			if !bytes.Equal(e.GetGuest().GetShare(), p.Guest.Share[:]) {
				t.Fatal("changed audit lacks guest")
			}
		}
	}
	for _, command := range manageCommands() {
		if !reasons[command.name] {
			t.Fatalf("missing audit for %s", command.name)
		}
	}
}

func TestManageOperationsAreForbiddenBelowManage(t *testing.T) {
	f, _ := managed(t)
	for _, level := range []apppb.ShareLevel{apppb.ShareLevel_SHARE_LEVEL_VIEW, apppb.ShareLevel_SHARE_LEVEL_MESSAGE, apppb.ShareLevel_SHARE_LEVEL_APPROVE} {
		q := whole(level)
		if level == apppb.ShareLevel_SHARE_LEVEL_APPROVE {
			q.ExpiresMs = time.Now().Add(time.Hour).UnixMilli()
		}
		_, p := f.invite(t, q)
		for _, command := range manageCommands() {
			refused(t, "forbidden", f.command(p, command.name, command.payload))
		}
		for _, query := range []struct {
			name    string
			payload proto.Message
		}{{"file.find", &apppb.FindFiles{}}, {"git.changes", &apppb.ListChanges{Scope: apppb.ChangeScope_CHANGE_SCOPE_UNCOMMITTED}}} {
			_, err := f.query(p, query.name, query.payload)
			refused(t, "forbidden", err)
		}
	}
}

func TestManageViewHasOnlyPublicAgentAndProviderFields(t *testing.T) {
	f, p := managed(t)
	page, err := f.ReadGuestEntities(f.ctx, p, prefix(p), 0, 10, 1<<20)
	must(t, err)
	view := &apppb.SharedSession{}
	must(t, proto.Unmarshal(page.Rows[0].Data, view))
	if view.GetSession().GetId() != sessionID || len(view.GetQueued()) != 2 {
		t.Fatal("MANAGE session or all queued messages missing")
	}
	// The owner's tokens are not a guest's to know.
	for _, q := range view.GetQueued() {
		if q.GetViaToken() != nil {
			t.Fatalf("a queued message shows a guest the token it came with: %v", q.GetViaToken())
		}
	}
	if view.GetAgent().GetId() != "fake" || len(view.GetAgent().GetModels()) == 0 || view.GetAgent().GetAccount() != nil || view.GetAgent().GetResume() != "" {
		t.Fatal("agent metadata missing or private fields exposed")
	}
	if len(view.GetProviders()) != 1 || !proto.Equal(view.GetProviders()[0], &apppb.Provider{Id: providerID, Name: "Synthetic provider"}) {
		t.Fatalf("provider fields exposed: %v", view.GetProviders())
	}
	for _, level := range []apppb.ShareLevel{apppb.ShareLevel_SHARE_LEVEL_VIEW, apppb.ShareLevel_SHARE_LEVEL_MESSAGE, apppb.ShareLevel_SHARE_LEVEL_APPROVE} {
		q := whole(level)
		if level == apppb.ShareLevel_SHARE_LEVEL_APPROVE {
			q.ExpiresMs = time.Now().Add(time.Hour).UnixMilli()
		}
		_, guest := f.invite(t, q)
		page, err := f.ReadGuestEntities(f.ctx, guest, prefix(guest), 0, 10, 1<<20)
		must(t, err)
		v := &apppb.SharedSession{}
		must(t, proto.Unmarshal(page.Rows[0].Data, v))
		if v.GetSession() != nil || v.GetAgent() != nil || len(v.GetProviders()) != 0 || len(v.GetQueued()) != 0 {
			t.Fatal("lower level saw management fields")
		}
	}
}

func TestGuestProjectionIncludesCapabilitiesByShareLevel(t *testing.T) {
	f, manager := managed(t)
	ag := &apppb.Agent{}
	must(t, f.Get(f.ctx, "agents", "fake", ag))
	ag.Steer = true
	ag.LivePermission = true
	ag.CompactInstructions = true
	must(t, f.Put(f.ctx, "agents", "fake", ag))

	readView := func(peer keywire.Peer) *apppb.SharedSession {
		t.Helper()
		page, err := f.ReadGuestEntities(f.ctx, peer, prefix(peer), 0, 10, 1<<20)
		must(t, err)
		v := &apppb.SharedSession{}
		must(t, proto.Unmarshal(page.Rows[0].Data, v))
		return v
	}

	// Manager sees full agent capabilities including steer and live permission.
	mv := readView(manager)
	if !mv.GetSteer() || !mv.GetAgent().GetSteer() || !mv.GetAgent().GetLivePermission() || !mv.GetAgent().GetCompactInstructions() {
		t.Fatalf("manager view missing capabilities: steer=%v agent=%+v", mv.GetSteer(), mv.GetAgent())
	}

	// Messaging and approval guests can steer their own turn without seeing manager-only Agent metadata.
	_, msgGuest := f.invite(t, whole(apppb.ShareLevel_SHARE_LEVEL_MESSAGE))
	msgView := readView(msgGuest)
	if !msgView.GetSteer() || msgView.GetAgent() != nil {
		t.Fatalf("message guest view: steer=%v agent=%v, want true/nil", msgView.GetSteer(), msgView.GetAgent())
	}

	approveQ := whole(apppb.ShareLevel_SHARE_LEVEL_APPROVE)
	approveQ.ExpiresMs = time.Now().Add(time.Hour).UnixMilli()
	_, approveGuest := f.invite(t, approveQ)
	approveView := readView(approveGuest)
	if !approveView.GetSteer() || approveView.GetAgent() != nil {
		t.Fatalf("approve guest view: steer=%v agent=%v, want true/nil", approveView.GetSteer(), approveView.GetAgent())
	}

	// View-only guests cannot message or steer.
	_, viewGuest := f.invite(t, whole(apppb.ShareLevel_SHARE_LEVEL_VIEW))
	if readView(viewGuest).GetSteer() {
		t.Fatal("view-only guest should not see steer capability")
	}

	// On an agent without steering/live permission, both manager and message guests see false.
	ag.Steer = false
	ag.LivePermission = false
	must(t, f.Put(f.ctx, "agents", "fake", ag))
	mv = readView(manager)
	if mv.GetSteer() || mv.GetAgent().GetSteer() || mv.GetAgent().GetLivePermission() {
		t.Fatalf("manager view reported disabled capabilities: steer=%v agent=%+v", mv.GetSteer(), mv.GetAgent())
	}
	if readView(msgGuest).GetSteer() {
		t.Fatal("message guest reported steer on non-steering agent")
	}
}

// A MANAGE guest's archive takes the shared session alone: one that
// would take a session it started too, outside the share, archives none.
func TestAGuestArchivesOnlyTheSharedSession(t *testing.T) {
	f, p := managed(t)
	const child = "sessioncccccccccccccccccccc"
	s := &apppb.Session{}
	must(t, f.Get(f.ctx, "sessions", sessionID, s))
	c := proto.CloneOf(s)
	c.Id, c.Title, c.Cwd = child, "Started by it", t.TempDir()
	must(t, f.NoteChild(f.ctx, sessionID, c))
	for _, cascade := range []bool{false, true} {
		err := f.command(p, "session.archive", &apppb.ArchiveSession{SessionId: sessionID, Cascade: cascade})
		refused(t, "forbidden", err)
		if strings.Contains(err.Error(), child) || strings.Contains(err.Error(), c.Title) {
			t.Fatal("archive revealed a private session")
		}
	}
	refused(t, "forbidden", f.command(p, "session.archiveReviewed", &apppb.ArchiveReviewed{SessionId: sessionID, Descendants: []string{child}}))
	refused(t, "has_descendants", f.command(p, "session.archiveLeaf", &apppb.ArchiveLeaf{SessionId: sessionID, CancelOnly: true}))
	for _, id := range []string{sessionID, child} {
		got := &apppb.Session{}
		must(t, f.Get(f.ctx, "sessions", id, got))
		if got.GetUnlisted() {
			t.Fatalf("a refused archive archived %s", id)
		}
	}
}

func TestManageGuestCannotPromoteCompaction(t *testing.T) {
	f, p := managed(t)
	refused(t, "forbidden", f.command(p, "session.compact", &apppb.CompactSession{SessionId: sessionID, Priority: "urgent"}))
	must(t, f.Enqueue(f.ctx, sessionID, &apppb.QueuedMessage{Command: &apppb.QueuedCommand{Kind: &apppb.QueuedCommand_Compact{Compact: &apppb.CompactSession{SessionId: sessionID}}}}))
	refused(t, "forbidden", f.command(p, "queue.reorder", &apppb.ReorderQueue{SessionId: sessionID, Ids: []int64{3, 1, 2}}))
	if f.queue(t)[0].Id != 1 {
		t.Fatal("guest promoted compaction")
	}
	must(t, f.command(p, "queue.remove", &apppb.Unqueue{SessionId: sessionID, Id: 3, Run: true}))
	if f.starting(t).GetCommand().GetCompact() != nil {
		t.Fatal("guest ran compaction early")
	}
}

func TestManageGuestCannotDetachSession(t *testing.T) {
	f, p := managed(t)
	refused(t, "forbidden", f.command(p, "session.update", &apppb.UpdateSession{SessionId: sessionID, Parent: proto.String("")}))
}
