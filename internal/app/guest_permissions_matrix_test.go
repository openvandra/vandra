package app

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/api"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
)

// TestGuestMethodPermissionMatrix exercises a real cross-Network guest across
// the full registered public contract (commands, queries, channels), verifying
// every allowed method at VIEW/MESSAGE/APPROVE/MANAGE levels and refusing every
// disallowed method, field, and removed legacy mirror.
func TestGuestMethodPermissionMatrix(t *testing.T) {
	p := newNodePair(t)
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "visible.txt"), []byte("hello\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := newFixtureWith(t, func(g *gate) Agent {
		return g
	}, func(a *App) {
		a.ShareNetwork = staticShareNetwork{network: p.network, key: p.k1.Public}
	})
	var netNode *keywire.Network
	var err error
	netNode, err = keywire.New(keywire.Config{
		Domain: Domain, App: "vandra", Network: p.network, Keypair: p.k1, Signer: p.s1, Roster: p.roster,
		Limits: keywire.DefaultLimits(), Extensions: []keywire.Extension{f.srv.Extension()},
		Guests:              f.app,
		AnonymousGuestsOnly: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.app.ShareTokens = netNode
	hs := httptest.NewServer(netNode)
	t.Cleanup(func() { _ = netNode.Close(); hs.Close() })
	wsURL := "ws" + strings.TrimPrefix(hs.URL, "http")
	if err := p.roster.Grant(p.s1, keywire.Grant{Kind: keywire.GrantNode, Name: "host", Endpoints: []string{wsURL}}); err != nil {
		t.Fatal(err)
	}
	mk, _ := keywire.GenerateKeypair()
	if err := p.roster.Grant(p.s1, keywire.Grant{Kind: keywire.GrantMember, Noise: mk.Public, Name: "owner-dev", Expires: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	devState, err := state.Open(t.Context(), state.Options{Store: memStore()})
	if err != nil {
		t.Fatal(err)
	}
	dev, err := keywire.New(keywire.Config{
		Domain: Domain, App: "vandra", Network: p.network, Keypair: mk, Roster: p.roster,
		Limits: keywire.DefaultLimits(), Extensions: []keywire.Extension{devState.Extension()},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dev.Close() })

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	memberCl, err := state.NewClient(state.ForPeer(dev, p.k1.Public), state.ClientOptions{RequestTimeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	for !dev.Connected(p.k1.Public) {
		if ctx.Err() != nil {
			t.Fatal("member device did not connect")
		}
		time.Sleep(time.Millisecond)
	}

	// Create two sessions: sidA is shared; sidB is private and must never be affected.
	if err := memberCl.Command(ctx, [16]byte{1}, "session.create", mustMarshal(&apppb.CreateSession{Id: sidA, Title: "Shared", Cwd: cwd, Agent: "gate"})); err != nil {
		t.Fatal(err)
	}
	if err := memberCl.Command(ctx, [16]byte{2}, "session.create", mustMarshal(&apppb.CreateSession{Id: sidB, Title: "Private", Cwd: t.TempDir(), Agent: "gate"})); err != nil {
		t.Fatal(err)
	}

	// Seed a pending review so we can verify even MANAGE guests cannot answer reviews via request.answer.
	const reviewID = "reviewaaaaaaaaaaaaaaaaaaaa"
	if err := f.srv.Update(ctx, func(tx state.Tx) error {
		if err := putMessage(tx, reviews, reviewID, &apppb.Review{Id: reviewID, Session: sidA, Text: "held"}); err != nil {
			return err
		}
		return saveIDs(tx, reviews, []string{reviewID})
	}); err != nil {
		t.Fatal(err)
	}

	var cmdSeq byte = 10
	nextID := func() [16]byte {
		cmdSeq++
		return [16]byte{cmdSeq}
	}

	// Helper to invite & connect a cross-Network guest at the requested level.
	connectGuest := func(level apppb.ShareLevel) (*state.Client, [16]byte, *keywire.Conn) {
		t.Helper()
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		req := &apppb.CreateInvite{
			Session:   sidA,
			Level:     level,
			InviteKey: pub,
			Scope:     &apppb.CreateInvite_Whole{Whole: &apppb.Whole{}},
		}
		if level >= apppb.ShareLevel_SHARE_LEVEL_APPROVE {
			req.ExpiresMs = time.Now().Add(time.Hour).UnixMilli()
		}
		invBytes, err := memberCl.CommandResult(ctx, nextID(), "share.invite", mustMarshal(req))
		if err != nil {
			t.Fatalf("invite level %v: %v", level, err)
		}
		var invitation apppb.ShareInvitation
		if err := proto.Unmarshal(invBytes, &invitation); err != nil {
			t.Fatal(err)
		}
		invBytes = invitation.GetToken()
		gKP, _ := keywire.GenerateKeypair()
		redeem, err := keywire.DialAnonymous(ctx, "vandra", wsURL, p.network, p.k1.Public, gKP, nil, Domain)
		if err != nil {
			t.Fatal(err)
		}
		shareTok, err := redeem.AcceptInvite(ctx, invBytes, priv, []byte("Guest"), nil)
		_ = redeem.Close()
		if err != nil {
			t.Fatal(err)
		}
		tok, err := keywire.VerifyToken(shareTok, p.network, time.Now(), Domain)
		if err != nil {
			t.Fatal(err)
		}
		conn, err := keywire.DialAnonymous(ctx, "vandra", wsURL, p.network, p.k1.Public, gKP, shareTok, Domain)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		cl, err := state.NewClient(conn, state.ClientOptions{RequestTimeout: 2 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		return cl, tok.Share, conn
	}

	mustRefuse := func(t *testing.T, label string, err error) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s: expected refusal, got nil", label)
		}
		var fail *state.Failure
		var rej *state.Rejection
		if errors.As(err, &fail) {
			if fail.Code != "forbidden" && fail.Code != "not_found" {
				t.Fatalf("%s: unexpected failure code %q (%v)", label, fail.Code, err)
			}
			return
		}
		if errors.As(err, &rej) {
			if rej.Code != "forbidden" {
				t.Fatalf("%s: unexpected rejection code %q (%v)", label, rej.Code, err)
			}
			return
		}
		t.Fatalf("%s: unexpected error type %T (%v)", label, err, err)
	}

	viewCl, _, _ := connectGuest(apppb.ShareLevel_SHARE_LEVEL_VIEW)
	msgCl, _, _ := connectGuest(apppb.ShareLevel_SHARE_LEVEL_MESSAGE)
	approveCl, _, _ := connectGuest(apppb.ShareLevel_SHARE_LEVEL_APPROVE)
	manageCl, manageShare, _ := connectGuest(apppb.ShareLevel_SHARE_LEVEL_MANAGE)

	// 1. VIEW guest is refused every allowed mutating command and MANAGE query.
	for _, tc := range []struct {
		name string
		body proto.Message
	}{
		{"session.send", &apppb.SendMessage{SessionId: sidA, Text: "nope"}},
		{"session.update", &apppb.UpdateSession{SessionId: sidA, Title: proto.String("nope")}},
		{"session.compact", &apppb.CompactSession{SessionId: sidA}},
		{"session.archive", &apppb.ArchiveSession{SessionId: sidA}},
		{"queue.remove", &apppb.Unqueue{SessionId: sidA, Id: 1}},
		{"queue.edit", &apppb.EditQueued{SessionId: sidA, Id: 1, Text: "x"}},
		{"queue.reorder", &apppb.ReorderQueue{SessionId: sidA, Ids: []int64{1}}},
		{"turn.cancel", &apppb.CancelTurn{SessionId: sidA}},
		{"request.answer", &apppb.AnswerRequest{RequestId: reviewID, Allow: true}},
	} {
		mustRefuse(t, "VIEW command "+tc.name, viewCl.Command(ctx, nextID(), tc.name, mustMarshal(tc.body)))
	}
	for _, q := range []struct {
		name string
		body proto.Message
	}{
		{filesQuery, &apppb.FindFiles{SessionId: sidA}},
		{changesQuery, &apppb.ListChanges{SessionId: sidA, Scope: apppb.ChangeScope_CHANGE_SCOPE_UNCOMMITTED}},
	} {
		_, err := viewCl.Query(ctx, q.name, mustMarshal(q.body))
		mustRefuse(t, "VIEW query "+q.name, err)
	}

	// 2. MESSAGE and APPROVE guests are refused MANAGE commands & queries.
	for label, cl := range map[string]*state.Client{"MESSAGE": msgCl, "APPROVE": approveCl} {
		for _, tc := range []struct {
			name string
			body proto.Message
		}{
			{"session.update", &apppb.UpdateSession{SessionId: sidA, Title: proto.String("nope")}},
			{"session.compact", &apppb.CompactSession{SessionId: sidA}},
			{"session.archive", &apppb.ArchiveSession{SessionId: sidA}},
			{"queue.reorder", &apppb.ReorderQueue{SessionId: sidA, Ids: []int64{1}}},
		} {
			mustRefuse(t, label+" command "+tc.name, cl.Command(ctx, nextID(), tc.name, mustMarshal(tc.body)))
		}
		for _, q := range []struct {
			name string
			body proto.Message
		}{
			{filesQuery, &apppb.FindFiles{SessionId: sidA}},
			{changesQuery, &apppb.ListChanges{SessionId: sidA, Scope: apppb.ChangeScope_CHANGE_SCOPE_UNCOMMITTED}},
		} {
			_, err := cl.Query(ctx, q.name, mustMarshal(q.body))
			mustRefuse(t, label+" query "+q.name, err)
		}
	}

	// 3. MANAGE guest: naming a session the share does not cover is refused;
	// allowed canonical queries & commands succeed (unwrapped payloads!).
	_, err = manageCl.Query(ctx, filesQuery, mustMarshal(&apppb.FindFiles{SessionId: sidB}))
	mustRefuse(t, "MANAGE file.find of another session", err)
	if b, err := manageCl.Query(ctx, filesQuery, mustMarshal(&apppb.FindFiles{SessionId: sidA})); err != nil {
		t.Fatalf("MANAGE file.find: %v", err)
	} else {
		var found apppb.FoundFiles
		if err := proto.Unmarshal(b, &found); err != nil || len(found.Files) != 1 || found.Files[0].Path != "visible.txt" {
			t.Fatalf("MANAGE file.find unexpected result: %+v (%v)", &found, err)
		}
	}
	if _, err := manageCl.Query(ctx, changesQuery, mustMarshal(&apppb.ListChanges{SessionId: sidA, Scope: apppb.ChangeScope_CHANGE_SCOPE_UNCOMMITTED})); err != nil {
		t.Fatalf("MANAGE git.changes: %v", err)
	}
	mustRefuse(t, "MANAGE session.update of another session", manageCl.Command(ctx, nextID(), "session.update", mustMarshal(&apppb.UpdateSession{SessionId: sidB, Title: proto.String("Taken")})))
	// Every method guests may call, a later one included, names the
	// session it acts on and is refused for one the share does not cover:
	// it goes through authorizeGuest. The methods that name none check
	// what they act on themselves, tested above and in their own tests.
	for _, m := range api.Node.Methods() {
		if !m.Callers.Has(api.ByGuest) {
			continue
		}
		if m.Session == nil {
			if m.Name != "api.catalogue" && m.Name != "request.answer" {
				t.Errorf("%s admits guests but names no (session) field", m.Name)
			}
			continue
		}
		req := dynamicpb.NewMessage(m.Input)
		req.Set(m.Session, protoreflect.ValueOfString(sidB))
		body, err := proto.Marshal(req)
		if err != nil {
			t.Fatal(err)
		}
		switch m.Kind {
		case apppb.MethodKind_METHOD_KIND_QUERY:
			_, err = manageCl.Query(ctx, m.Name, body)
		case apppb.MethodKind_METHOD_KIND_COMMAND:
			err = manageCl.Command(ctx, nextID(), m.Name, body)
		default:
			t.Errorf("%s admits guests as a %s, which this test does not cover", m.Name, m.Kind)
			continue
		}
		mustRefuse(t, "MANAGE "+m.Name+" of another session", err)
	}
	// session.update: title & permission allowed; router & dangerous refused!
	if err := manageCl.Command(ctx, nextID(), "session.update", mustMarshal(&apppb.UpdateSession{SessionId: sidA, Title: proto.String("Updated by guest")})); err != nil {
		t.Fatalf("MANAGE session.update title: %v", err)
	}
	if f.session(sidA).GetTitle() != "Updated by guest" || f.session(sidB).GetTitle() != "Private" {
		t.Fatalf("session.update affected wrong session: A=%q B=%q", f.session(sidA).GetTitle(), f.session(sidB).GetTitle())
	}
	mustRefuse(t, "MANAGE session.update router", manageCl.Command(ctx, nextID(), "session.update", mustMarshal(&apppb.UpdateSession{SessionId: sidA, Router: proto.String("manual")})))
	mustRefuse(t, "MANAGE session.update dangerous", manageCl.Command(ctx, nextID(), "session.update", mustMarshal(&apppb.UpdateSession{SessionId: sidA, Permission: proto.String(dangerous), PermissionRevision: proto.Int64(f.session(sidA).GetPermissionRevision())})))
	// request.answer cannot answer a review even for MANAGE!
	mustRefuse(t, "MANAGE request.answer on review", manageCl.Command(ctx, nextID(), "request.answer", mustMarshal(&apppb.AnswerRequest{RequestId: reviewID, Allow: true})))

	// session.send, queue.edit, queue.remove, turn.cancel, session.archive all work on canonical methods.
	if err := msgCl.Command(ctx, nextID(), "session.send", mustMarshal(&apppb.SendMessage{SessionId: sidA, Text: "hold-1"})); err != nil {
		t.Fatalf("MESSAGE session.send: %v", err)
	}
	f.started("hold-1")
	if err := msgCl.Command(ctx, nextID(), "session.send", mustMarshal(&apppb.SendMessage{SessionId: sidA, Text: "queued-1"})); err != nil {
		t.Fatalf("MESSAGE session.send queued-1: %v", err)
	}
	if err := manageCl.Command(ctx, nextID(), "session.send", mustMarshal(&apppb.SendMessage{SessionId: sidA, Text: "queued-2"})); err != nil {
		t.Fatalf("MANAGE session.send queued-2: %v", err)
	}
	if err := manageCl.Command(ctx, nextID(), "queue.edit", mustMarshal(&apppb.EditQueued{SessionId: sidA, Id: 2, Text: "edited-1"})); err != nil {
		t.Fatalf("MANAGE queue.edit: %v", err)
	}
	mustRefuse(t, "MANAGE queue.reorder", manageCl.Command(ctx, nextID(), "queue.reorder", mustMarshal(&apppb.ReorderQueue{SessionId: sidA, Ids: []int64{3, 2}})))
	if err := manageCl.Command(ctx, nextID(), "queue.remove", mustMarshal(&apppb.Unqueue{SessionId: sidA, Id: 3})); err != nil {
		t.Fatalf("MANAGE queue.remove 3: %v", err)
	}
	if err := manageCl.Command(ctx, nextID(), "queue.remove", mustMarshal(&apppb.Unqueue{SessionId: sidA, Id: 2})); err != nil {
		t.Fatalf("MANAGE queue.remove 2: %v", err)
	}
	if err := approveCl.Command(ctx, nextID(), "turn.cancel", mustMarshal(&apppb.CancelTurn{SessionId: sidA})); err != nil {
		t.Fatalf("APPROVE turn.cancel: %v", err)
	}
	f.agent.release <- nil
	f.waitIdle(sidA)
	if err := manageCl.Command(ctx, nextID(), "session.archive", mustMarshal(&apppb.ArchiveSession{SessionId: sidA})); err != nil {
		t.Fatalf("MANAGE session.archive: %v", err)
	}
	if !f.session(sidA).GetUnlisted() || f.session(sidB).GetUnlisted() {
		t.Fatalf("session.archive affected wrong session: A=%v B=%v", f.session(sidA).GetUnlisted(), f.session(sidB).GetUnlisted())
	}

	// 4. EVERY disallowed command across the entire public contract is refused to MANAGE guest!
	refusedCommands := []string{
		deliverCommand, sendCommand, waitCommand, fileShowCommand,
		inviteQuery, handoffQuery, httpsQuery, "relay.set", connectCloudflareQuery, disconnectCloudflareQuery, cancelCloudflareQuery,
		"network.rename", "node.rename", lanQuery, lanAPIQuery, updateCheckQuery, updateInstallQuery, updateSetQuery,
		browserOpenQuery, browserActQuery, browserEvaluateCommand, browserConsoleCommand, browserMediaCommand, browserDownloadQuery, browserSelectedQuery, browserCheckQuery,
		passwordQuery, "admission.configure", addWorktreeQuery, openQuery, releaseQuery,
		"command.stop", "agent.discoverModels", "agent.refreshLimits",
		"exit.offer", "exit.revoke", "exit.setExpiry", "exit.add", "exit.remove", "exit.setParticipation", "exit.setErrors",
		"share.invite", "share.revoke", "share.join", "share.leave",
		// Removed legacy share.* mirrors must also never succeed.
		"share.send", "share.unqueue", "share.editQueued", "share.cancel", "share.model", "share.permission", "share.rename", "share.compact", "share.archive", "share.reorderQueue",
	}
	for name := range f.app.commands() {
		if !guestAllowedCommand(name) {
			refusedCommands = append(refusedCommands, name)
		}
	}
	for _, name := range refusedCommands {
		mustRefuse(t, "MANAGE refused command "+name, manageCl.Command(ctx, nextID(), name, nil))
	}

	// 5. EVERY disallowed query across the entire public contract is refused to MANAGE guest!
	refusedQueries := []string{
		listSessionsQuery, readSessionQuery, transcriptFromQuery, transcriptBackQuery, transcriptFindQuery,
		partyQuery, actQuery, searchQuery, "relay.list",
		browserListQuery, browserOutlineQuery, browserScreenshotQuery, browserClipboardQuery, browserFrameableQuery,
		dirsQuery, worktreesQuery, branchQuery,
		enginesQuery, providerModelsQuery, providerCatalogQuery, providerResolveQuery,
		"provider.cleanup", stampsQuery, pullQuery, changedQuery,
		providerPluginCatalogQuery, providerPluginChangedQuery, providerDirectoryQuery, providerAdminUIQuery,
		sharedRelaysQuery, relaysChangedQuery, sharedVoiceQuery, voiceChangedQuery,
		sharedDefaultsQuery, defaultsChangedQuery, sharedRouterQuery, routerChangedQuery,
		sharedAntigravityQuery, antigravityChangedQuery,
		voiceReachQuery, sharedCloudflareQuery, cloudflareChangedQuery, buildQuery, releaseNotesQuery,
		"exit.status", "exit.hostEngines", "exit.shared",
		// Removed legacy share.* mirror queries.
		"share.files", "share.changes",
	}
	for _, name := range refusedQueries {
		_, err := manageCl.Query(ctx, name, nil)
		mustRefuse(t, "MANAGE refused query "+name, err)
	}

	// 6. EVERY channel is refused to MANAGE guest!
	for _, name := range []string{browserViewChannel, "terminal.view", commandOutputChannel, voiceDictateChannel, "agent.signIn", "provider.signIn", bridgeChannel, resumeChannel, providerProxyChannel} {
		ch, err := manageCl.OpenChannel(ctx, name, nil)
		if err == nil {
			_, err = ch.Recv(ctx)
			_ = ch.Close()
		}
		mustRefuse(t, "MANAGE refused channel "+name, err)
	}

	// 7. Revoking the share disconnects the guest immediately.
	if err := memberCl.Command(ctx, nextID(), "share.revoke", mustMarshal(&apppb.RevokeShare{Id: manageShare[:]})); err != nil {
		t.Fatalf("share.revoke: %v", err)
	}
	if _, err := manageCl.Query(ctx, filesQuery, mustMarshal(&apppb.FindFiles{})); err == nil {
		t.Fatal("revoked guest queried file.find")
	}
}

type staticShareNetwork struct {
	network keywire.NetworkID
	key     keywire.Key
}

func (staticShareNetwork) NetworkName() string { return "Test Net" }
func (s staticShareNetwork) ShareReach() ShareReach {
	return ShareReach{Network: s.network, NodeKey: s.key}
}
