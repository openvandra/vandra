//go:build linux || darwin

package agyacp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/agentplugin"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type agyNode struct {
	ctx      context.Context
	srv      *state.State
	client   *state.Client
	command  func(string, proto.Message)
	waitTurn func(string, int64) *apppb.Session
}

func startAgyNode(t *testing.T, agy app.Agent) agyNode {
	t.Helper()
	store, err := state.NewMemStore(state.DefaultMemLimits())
	if err != nil {
		t.Fatal(err)
	}
	a := app.New(app.Offered{ID: "agy-acp", Name: "Antigravity", Agent: agy})
	a.Secrets = filepath.Join(t.TempDir(), "secrets")
	srv, err := state.Open(t.Context(), state.Options{
		Store:        store,
		Limits:       app.Limits(),
		QueryTimeout: app.QueryTimeout,
		Collections:  a.Collections(),
		Feeds:        a.Feeds(),
		OnRefused:    a.GuestRefused,
		OnSubscribed: a.GuestSubscribed,
		Authorize:    a.Authorize,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Register(srv); err != nil {
		t.Fatal(err)
	}

	runCtx, stopApp := context.WithCancel(t.Context())
	appDone := make(chan error, 1)
	go func() { appDone <- a.Run(runCtx) }()
	t.Cleanup(func() {
		stopApp()
		if err := <-appDone; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("app stopped with %v", err)
		}
	})

	// Wire a real loopback keywire Node + member device client so ReadLog and
	// session.read run through the full Node stack.
	genesis := keywire.NewSigner([32]byte{11})
	network := keywire.GenesisNetwork(genesis.Public(), app.Domain)
	roster, err := keywire.OpenRoster(network, keywire.MemoryRosterStore(), time.Now, app.Domain)
	if err != nil {
		t.Fatal(err)
	}
	nk, _ := keywire.GenerateKeypair()
	if err := roster.Grant(genesis, keywire.Grant{Kind: keywire.GrantOwnerAdd, Signing: genesis.Public(), Noise: nk.Public, Name: "node"}); err != nil {
		t.Fatal(err)
	}
	node, err := keywire.New(keywire.Config{
		Domain:     app.Domain,
		App:        "vandra",
		Network:    network,
		Keypair:    nk,
		Signer:     genesis,
		Roster:     roster,
		Limits:     keywire.DefaultLimits(),
		Extensions: []keywire.Extension{srv.Extension()},
	})
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewServer(node)
	t.Cleanup(func() { _ = node.Close(); hs.Close() })
	if err := roster.Grant(genesis, keywire.Grant{
		Kind:      keywire.GrantNode,
		Name:      "node",
		Endpoints: []string{"ws" + strings.TrimPrefix(hs.URL, "http")},
	}); err != nil {
		t.Fatal(err)
	}
	mk, _ := keywire.GenerateKeypair()
	if err := roster.Grant(genesis, keywire.Grant{
		Kind:    keywire.GrantMember,
		Noise:   mk.Public,
		Name:    "phone",
		Expires: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	devStore, err := state.NewMemStore(state.DefaultMemLimits())
	if err != nil {
		t.Fatal(err)
	}
	devState, err := state.Open(t.Context(), state.Options{Store: devStore})
	if err != nil {
		t.Fatal(err)
	}
	dev, err := keywire.New(keywire.Config{
		Domain:     app.Domain,
		App:        "vandra",
		Network:    network,
		Keypair:    mk,
		Roster:     roster,
		Limits:     keywire.DefaultLimits(),
		Extensions: []keywire.Extension{devState.Extension()},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dev.Close() })

	testCtx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	cl, err := state.NewClient(state.ForPeer(dev, nk.Public), state.ClientOptions{RequestTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	for !dev.Connected(nk.Public) {
		if testCtx.Err() != nil {
			t.Fatal("member client did not connect to Node")
		}
		time.Sleep(5 * time.Millisecond)
	}

	var cmdSeq byte
	mustCmd := func(name string, m proto.Message) {
		t.Helper()
		b, err := proto.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		cmdSeq++
		if err := cl.Command(testCtx, [16]byte{cmdSeq}, name, b); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}

	readSessionRow := func(sid string) *apppb.Session {
		t.Helper()
		rec, ok, err := srv.Get(testCtx, "sessions", sid)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			return nil
		}
		var s apppb.Session
		if err := proto.Unmarshal(rec.Data, &s); err != nil {
			t.Fatal(err)
		}
		return &s
	}

	waitTurnDone := func(sid string, wantTurns int64) *apppb.Session {
		t.Helper()
		for {
			if s := readSessionRow(sid); s != nil && s.GetState() == apppb.SessionState_SESSION_STATE_IDLE && s.GetTurns() >= wantTurns {
				if st := s.GetLastTurn().GetStatus(); st != apppb.TurnStatus_TURN_STATUS_COMPLETED {
					t.Fatalf("session %s turn failed: %+v", sid, s.GetLastTurn())
				}
				return s
			}
			if testCtx.Err() != nil {
				t.Fatalf("timed out waiting for session %s turn %d (row=%+v)", sid, wantTurns, readSessionRow(sid))
			}
			time.Sleep(15 * time.Millisecond)
		}
	}

	// Wait until App.Run has published agy-acp.
	for {
		if _, ok, err := srv.Get(testCtx, "agents", "agy-acp"); err == nil && ok {
			break
		}
		if testCtx.Err() != nil {
			t.Fatal("agy-acp agent row was not published")
		}
		time.Sleep(10 * time.Millisecond)
	}

	return agyNode{testCtx, srv, cl, mustCmd, waitTurnDone}
}

func TestNodeSendsTypedModelWithOnlyDefault(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GEMINI_API_KEY", "")
	dir, cwd := t.TempDir(), t.TempDir()
	o := fakeOptions(t, googleTier)
	o.Models = []string{""}
	first := startIn(t, dir, o, "")
	seed := &output{}
	sid := uri.NewID().String()
	if err := first.Turn(ctx(t), app.SessionRef{ID: sid, Cwd: cwd, Model: "A", Effort: "low"}, app.Prompt{Text: "seed"}, seed); err != nil {
		t.Fatal(err)
	}
	first.Close()

	b, err := json.Marshal(o)
	if err != nil {
		t.Fatal(err)
	}
	plugin, err := agentplugin.Start(ctx(t), "agy-acp", []string{os.Args[0]}, agentplugin.Init{
		Dir: dir, ExtraEnv: []string{fakeEnv + "=" + string(b), pluginEnv + "=" + t.TempDir()},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(plugin.Close)
	node := startAgyNode(t, plugin)
	for {
		rec, ok, err := node.srv.Get(node.ctx, "agents", "agy-acp")
		var agent apppb.Agent
		if err != nil || !ok {
			t.Fatalf("agent row: ok=%v err=%v", ok, err)
		}
		if err := proto.Unmarshal(rec.Data, &agent); err != nil {
			t.Fatal(err)
		}
		if models := agent.GetModels(); len(models) > 0 {
			if len(models) != 1 || models[0].GetId() != "" || models[0].GetName() != "Default" {
				t.Fatalf("expected only Default, got %v", models)
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Restore the binding from the previous process. The model change and
	// the prompt both go through the member client's normal commands.
	node.command("session.create", &apppb.CreateSession{Id: sid, Agent: "agy-acp", Cwd: cwd, Model: "A"})
	if err := node.srv.Update(node.ctx, func(tx state.Tx) error {
		b, ok, err := tx.Get("sessions", sid)
		if err != nil {
			return err
		}
		if !ok {
			return errors.New("missing session")
		}
		var s apppb.Session
		if err := proto.Unmarshal(b, &s); err != nil {
			return err
		}
		s.Native, s.Effort = seed.bound, "low"
		b, err = proto.Marshal(&s)
		if err != nil {
			return err
		}
		return tx.Put("sessions", sid, b)
	}); err != nil {
		t.Fatal(err)
	}
	node.command("session.update", &apppb.UpdateSession{SessionId: sid, Model: proto.String("B"), Effort: proto.String("")})
	node.command("session.send", &apppb.SendMessage{SessionId: sid, Text: "send once"})
	row := node.waitTurn(sid, 1)
	if row.Native != seed.bound || !row.CustomModel || row.Model != "B" || row.Effort != "" || row.GetLastTurn().GetCode() != "" {
		t.Fatalf("typed model not delivered: %v", row)
	}
	sessions := savedFakeSessions(t, o.Dir)
	got := sessions[seed.bound]
	if len(sessions) != 1 || got.Model != "B" || got.Effort != "low" || len(got.Turns) != 2 || got.Turns[1][0] != "send once" {
		t.Fatalf("expected one prompt on B with the reported effort and no probe: %+v", sessions)
	}
}

func TestNodeReadsLocalAccountDefaultAndSwitchedTranscripts(t *testing.T) {
	realHome := t.TempDir()
	pluginDir := t.TempDir()
	agy, _ := newTestAgent(t, pluginDir, realHome, fakeOptions(t, googleTier), fakeCLIConfig{
		LoginEmail: "work@example.com",
	})

	node := startAgyNode(t, agy)
	testCtx, srv, cl := node.ctx, node.srv, node.client
	mustCmd, waitTurnDone := node.command, node.waitTurn

	assertTranscriptContains := func(label, sid string, wantUser, wantAgent []string) {
		t.Helper()
		// 1) SubscribeLog + ReadLog ("transcript/<sid>")
		sub, err := cl.SubscribeLog(testCtx, "transcript/"+sid, state.LogFrom{Tail: 200})
		if err != nil {
			t.Fatalf("%s SubscribeLog: %v", label, err)
		}
		tailBatch, err := sub.Next(testCtx)
		_ = sub.Close()
		if err != nil {
			t.Fatalf("%s SubscribeLog.Next: %v", label, err)
		}
		page, err := cl.ReadLog(testCtx, "transcript/"+sid, tailBatch.Epoch, uint64(len(tailBatch.Entries)), 200)
		if err != nil {
			t.Fatalf("%s ReadLog: %v", label, err)
		}
		var logUsers, logAgents []string
		for _, entry := range page.Entries {
			var it apppb.Item
			if err := proto.Unmarshal(entry, &it); err != nil {
				t.Fatalf("%s unmarshal log item: %v", label, err)
			}
			if u := it.GetUser(); u != nil {
				logUsers = append(logUsers, u.GetText())
			}
			if ag := it.GetAgent(); ag != nil {
				logAgents = append(logAgents, ag.GetText())
			}
		}
		allLogUsers := strings.Join(logUsers, "\n")
		allLogAgents := strings.Join(logAgents, "\n")
		for _, want := range wantUser {
			if !strings.Contains(allLogUsers, want) {
				t.Fatalf("%s ReadLog missing user prompt %q; got users=%q agents=%q (entries=%d)", label, want, allLogUsers, allLogAgents, len(page.Entries))
			}
		}
		for _, want := range wantAgent {
			if !strings.Contains(allLogAgents, want) {
				t.Fatalf("%s ReadLog missing agent reply %q; got users=%q agents=%q (entries=%d)", label, want, allLogUsers, allLogAgents, len(page.Entries))
			}
		}

		// 2) session.read query
		reqBytes, err := proto.Marshal(&apppb.ReadSession{Id: sid})
		if err != nil {
			t.Fatal(err)
		}
		respBytes, err := cl.Query(testCtx, "session.read", reqBytes)
		if err != nil {
			t.Fatalf("%s session.read: %v", label, err)
		}
		var readResp apppb.SessionRead
		if err := proto.Unmarshal(respBytes, &readResp); err != nil {
			t.Fatalf("%s unmarshal session.read: %v", label, err)
		}
		var readUsers, readAgents []string
		for _, turn := range readResp.GetTurns() {
			switch turn.GetRole() {
			case "user":
				readUsers = append(readUsers, turn.GetText())
			case "assistant":
				readAgents = append(readAgents, turn.GetText())
			}
		}
		allReadUsers := strings.Join(readUsers, "\n")
		allReadAgents := strings.Join(readAgents, "\n")
		for _, want := range wantUser {
			if !strings.Contains(allReadUsers, want) {
				t.Fatalf("%s session.read missing user prompt %q; got users=%q agents=%q (turns=%d)", label, want, allReadUsers, allReadAgents, len(readResp.GetTurns()))
			}
		}
		for _, want := range wantAgent {
			if !strings.Contains(allReadAgents, want) {
				t.Fatalf("%s session.read missing agent reply %q; got users=%q agents=%q (turns=%d)", label, want, allReadUsers, allReadAgents, len(readResp.GetTurns()))
			}
		}
	}

	// 1. Added local agent account: save, seed synthetic isolated token, mark ready, run 1 turn.
	acctA := uri.NewID().String()
	mustCmd("provider.save", &apppb.SaveProvider{
		Id:    acctA,
		Name:  "Work",
		Kind:  apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT,
		Local: true,
		Agent: "agy-acp",
	})
	writeSyntheticToken(t, filepath.Join(pluginDir, "accounts", acctA, "home"), "work@example.com", "acct-a-token")
	if err := srv.Update(testCtx, func(tx state.Tx) error {
		b, ok, err := tx.Get("providers", acctA)
		if err != nil || !ok {
			t.Fatalf("load provider %s: ok=%v err=%v", acctA, ok, err)
		}
		var p apppb.Provider
		if err := proto.Unmarshal(b, &p); err != nil {
			return err
		}
		p.State = apppb.AgentState_AGENT_STATE_READY
		p.Account = &apppb.AgentAccount{Label: "Google AI Pro", Email: "work@example.com"}
		p.AccountModels = []*apppb.Model{{Id: "gemini-a", Name: "Gemini A"}}
		out, err := proto.Marshal(&p)
		if err != nil {
			return err
		}
		return tx.Put("providers", acctA, out)
	}); err != nil {
		t.Fatal(err)
	}

	sAdded := uri.NewID().String()
	mustCmd("session.create", &apppb.CreateSession{
		Id:       sAdded,
		Agent:    "agy-acp",
		Cwd:      t.TempDir(),
		Provider: acctA,
		Model:    "gemini-a",
		Prompt:   "hello from added account",
	})
	addedRow := waitTurnDone(sAdded, 1)
	if addedRow.GetNative() == "" {
		t.Fatal("added account session did not bind native id")
	}
	assertTranscriptContains(
		"added account",
		sAdded,
		[]string{"hello from added account"},
		[]string{"Heard: hello from added account"},
	)

	// 2. Default account: run 1 turn and read via ReadLog + session.read.
	sDefault := uri.NewID().String()
	mustCmd("session.create", &apppb.CreateSession{
		Id:     sDefault,
		Agent:  "agy-acp",
		Cwd:    t.TempDir(),
		Prompt: "hello from default account",
	})
	waitTurnDone(sDefault, 1)
	assertTranscriptContains(
		"default account",
		sDefault,
		[]string{"hello from default account"},
		[]string{"Heard: hello from default account"},
	)

	// 3. Switched-account session: PriorNatives recorded under acctA, current turn under default.
	addedTranscriptPath := filepath.Join(pluginDir, "transcripts", addedRow.GetNative()+".jsonl")
	fi, err := os.Stat(addedTranscriptPath)
	if err != nil {
		t.Fatalf("stat added transcript %s: %v", addedTranscriptPath, err)
	}
	sSwitched := uri.NewID().String()
	mustCmd("session.create", &apppb.CreateSession{
		Id:    sSwitched,
		Agent: "agy-acp",
		Cwd:   t.TempDir(),
	})
	if err := srv.Update(testCtx, func(tx state.Tx) error {
		b, ok, err := tx.Get("sessions", sSwitched)
		if err != nil || !ok {
			t.Fatalf("load session %s: ok=%v err=%v", sSwitched, ok, err)
		}
		var s apppb.Session
		if err := proto.Unmarshal(b, &s); err != nil {
			return err
		}
		s.PriorNatives = []*apppb.PriorNative{{Native: addedRow.GetNative(), Size: fi.Size()}}
		out, err := proto.Marshal(&s)
		if err != nil {
			return err
		}
		return tx.Put("sessions", sSwitched, out)
	}); err != nil {
		t.Fatal(err)
	}
	mustCmd("session.send", &apppb.SendMessage{
		SessionId: sSwitched,
		Text:      "second half after switch",
	})
	waitTurnDone(sSwitched, 1)
	assertTranscriptContains(
		"switched account with PriorNatives",
		sSwitched,
		[]string{"hello from added account", "second half after switch"},
		[]string{"Heard: hello from added account", "Heard: second half after switch"},
	)
}
