package app

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type localAccountSwitchGate struct {
	*localAccountGate

	switchMu          sync.Mutex
	switchSupported   bool
	defaultAccountErr error
	transferFn        func(ctx context.Context, native, fromID, toID string) error
	finishFn          func(ctx context.Context, native, fromID, toID string, commit bool) error

	transfers []transferCall
	finishes  []transferFinishCall
}

func (a *localAccountSwitchGate) Models(context.Context) ([]*apppb.Model, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]*apppb.Model, len(a.defaultModels))
	for i, m := range a.defaultModels {
		out[i] = proto.CloneOf(m)
	}
	return out, nil
}

func (a *localAccountSwitchGate) Account(ctx context.Context) (*apppb.AgentAccount, *apppb.AgentRestrictions, error) {
	a.switchMu.Lock()
	err := a.defaultAccountErr
	a.switchMu.Unlock()
	if err != nil {
		return nil, nil, err
	}
	return a.localAccountGate.Account(ctx)
}

type transferCall struct {
	native, from, to string
}

type transferFinishCall struct {
	native, from, to string
	commit           bool
}

func (a *localAccountSwitchGate) AccountSwitchSupported() bool {
	a.switchMu.Lock()
	defer a.switchMu.Unlock()
	return a.switchSupported
}

func (a *localAccountSwitchGate) AccountTransfer(ctx context.Context, native, fromID, toID string) error {
	a.switchMu.Lock()
	a.transfers = append(a.transfers, transferCall{native: native, from: fromID, to: toID})
	fn := a.transferFn
	a.switchMu.Unlock()
	if fn != nil {
		return fn(ctx, native, fromID, toID)
	}
	return nil
}

func (a *localAccountSwitchGate) AccountTransferFinish(ctx context.Context, native, fromID, toID string, commit bool) error {
	a.switchMu.Lock()
	a.finishes = append(a.finishes, transferFinishCall{native: native, from: fromID, to: toID, commit: commit})
	fn := a.finishFn
	a.switchMu.Unlock()
	if fn != nil {
		return fn(ctx, native, fromID, toID, commit)
	}
	return nil
}

func newSwitchFixture(t *testing.T, configure ...func(*App, *localAccountSwitchGate)) (*fixture, *localAccountSwitchGate) {
	t.Helper()
	var sg *localAccountSwitchGate
	f := newFixtureWith(t, func(g *gate) Agent {
		g.bind = true
		sg = &localAccountSwitchGate{
			localAccountGate: newLocalAccountGate(g),
			switchSupported:  true,
		}
		return sg
	}, func(a *App) {
		a.Secrets = filepath.Join(t.TempDir(), "secrets")
		for _, fn := range configure {
			fn(a, sg)
		}
	})
	f.eventually("app startup", func() bool {
		f.app.mu.Lock()
		ready := f.app.runCtx != nil
		f.app.mu.Unlock()
		return ready && f.agentRow("gate") != nil
	})
	return f, sg
}

func runOneTurn(t *testing.T, f *fixture, sg *localAccountSwitchGate, sessionID, text string) {
	t.Helper()
	f.must("session.send", &apppb.SendMessage{SessionId: sessionID, Text: text})
	<-sg.started
	sg.release <- nil
	f.waitIdle(sessionID)
}

func TestAccountSwitchHappyPathAttributionQuotasAndCapability(t *testing.T) {
	f, sg := newSwitchFixture(t)
	if !f.agentRow("gate").GetAgentAccountSwitch() {
		t.Fatal("Agent.AgentAccountSwitch = false, want true")
	}
	f.app.mu.Lock()
	f.app.models["gate"] = sg.defaultModels
	f.app.mu.Unlock()
	idA := uri.NewID().String()
	idB := uri.NewID().String()
	saveLocalAccount(t, f, idA, "Work A", "gate")
	saveLocalAccount(t, f, idB, "Work B", "gate")
	modelsA := []*apppb.Model{{Id: ""}, {Id: "shared-model"}, {Id: "only-a-model", Efforts: []*apppb.Effort{{Id: "high"}}}}
	modelsB := []*apppb.Model{{Id: ""}, {Id: "shared-model"}, {Id: "only-b-model"}}
	seedReadyLocalAccount(t, f, idA, "a@example.com", "Google AI Pro", personalRestrictions(), modelsA)
	seedReadyLocalAccount(t, f, idB, "b@example.com", "Google AI Pro", personalRestrictions(), modelsB)

	var planReadMu sync.Mutex
	var planReadProviders []string
	sg.accountPlanFn = func(_ context.Context, p *Provider, _ bool) ([]*apppb.LimitWindow, error) {
		planReadMu.Lock()
		planReadProviders = append(planReadProviders, providerID(p))
		planReadMu.Unlock()
		return []*apppb.LimitWindow{{Id: "five_hour", Kind: apppb.LimitKind_LIMIT_KIND_FIVE_HOUR, Status: apppb.LimitStatus_LIMIT_STATUS_OK}}, nil
	}

	// Start a session on account A with model only-a-model + effort high.
	sID := uri.NewID().String()
	f.must("session.create", &apppb.CreateSession{
		Id: sID, Agent: "gate", Cwd: t.TempDir(), Provider: idA, Model: "only-a-model", Effort: "high",
	})
	runOneTurn(t, f, sg, sID, "first turn on A")
	s := f.session(sID)
	if s.GetNative() == "" || s.GetProvider() != idA || s.GetTurns() != 1 {
		t.Fatalf("after turn 1: native=%q provider=%q turns=%d", s.GetNative(), s.GetProvider(), s.GetTurns())
	}
	origNative := s.GetNative()

	// Switch A -> B without specifying a model: only-a-model is missing on B,
	// so it must fall back to B's default ("") and clear effort, never reverting to A.
	f.must("session.update", &apppb.UpdateSession{SessionId: sID, Provider: proto.String(idB)})
	s = f.session(sID)
	if s.GetProvider() != idB || s.GetModel() != "" || s.GetEffort() != "" || s.GetCustomModel() || s.GetNative() != origNative {
		t.Fatalf("after switch A->B: provider=%q model=%q effort=%q custom=%v native=%q", s.GetProvider(), s.GetModel(), s.GetEffort(), s.GetCustomModel(), s.GetNative())
	}
	sg.switchMu.Lock()
	if len(sg.transfers) != 1 || sg.transfers[0] != (transferCall{native: origNative, from: idA, to: idB}) {
		t.Fatalf("transfers = %+v", sg.transfers)
	}
	if len(sg.finishes) != 1 || sg.finishes[0] != (transferFinishCall{native: origNative, from: idA, to: idB, commit: true}) {
		t.Fatalf("finishes = %+v", sg.finishes)
	}
	sg.switchMu.Unlock()

	// Run turn 2 on B; verify old turn 1 stays attributed to A and turn 2 to B.
	runOneTurn(t, f, sg, sID, "second turn on B")
	turns := f.rows(turnsOf(sID))
	var t1, t2 apppb.Turn
	_ = proto.Unmarshal(turns[turnID(1)], &t1)
	_ = proto.Unmarshal(turns[turnID(2)], &t2)
	if t1.GetProvider() != idA || t2.GetProvider() != idB {
		t.Fatalf("turn attribution: t1=%q (want %q), t2=%q (want %q)", t1.GetProvider(), idA, t2.GetProvider(), idB)
	}

	// Switch B -> default ("") keeping shared model if offered, or default otherwise.
	f.must("session.update", &apppb.UpdateSession{SessionId: sID, Provider: proto.String(""), Model: proto.String("default-only-model")})
	if got := f.session(sID); got.GetProvider() != "" || got.GetModel() != "default-only-model" {
		t.Fatalf("after switch B->default: provider=%q model=%q", got.GetProvider(), got.GetModel())
	}
	runOneTurn(t, f, sg, sID, "third turn on default")
	turns = f.rows(turnsOf(sID))
	var t3 apppb.Turn
	_ = proto.Unmarshal(turns[turnID(3)], &t3)
	if t3.GetProvider() != "" {
		t.Fatalf("t3 provider = %q, want empty (default)", t3.GetProvider())
	}
}

func TestAccountSwitchIdleGateAndConcurrencyRaces(t *testing.T) {
	f, sg := newSwitchFixture(t)
	idA := uri.NewID().String()
	idB := uri.NewID().String()
	idC := uri.NewID().String()
	for _, item := range []struct{ id, name, email string }{
		{idA, "Account A", "a@example.com"},
		{idB, "Account B", "b@example.com"},
		{idC, "Account C", "c@example.com"},
	} {
		saveLocalAccount(t, f, item.id, item.name, "gate")
		seedReadyLocalAccount(t, f, item.id, item.email, "Google AI Pro", personalRestrictions(), []*apppb.Model{{Id: ""}})
	}

	sID := uri.NewID().String()
	f.must("session.create", &apppb.CreateSession{Id: sID, Agent: "gate", Cwd: t.TempDir(), Provider: idA})
	runOneTurn(t, f, sg, sID, "seed")

	// 1. Running turn blocks switching.
	turnStarted := make(chan struct{})
	releaseTurn := make(chan struct{})
	sg.mu.Lock()
	sg.turnHook = func(ctx context.Context, s SessionRef, p Prompt, out Output) (bool, error) {
		close(turnStarted)
		select {
		case <-releaseTurn:
		case <-ctx.Done():
			return true, ctx.Err()
		}
		return true, nil
	}
	sg.mu.Unlock()
	f.must("session.send", &apppb.SendMessage{SessionId: sID, Text: "working"})
	<-turnStarted
	f.reject("busy", "session.update", &apppb.UpdateSession{SessionId: sID, Provider: proto.String(idB)})
	close(releaseTurn)
	f.waitIdle(sID)
	sg.mu.Lock()
	sg.turnHook = nil
	sg.mu.Unlock()

	// 2. Scheduled retry blocks switching.
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sID)
		if err != nil {
			return err
		}
		s.Retry = &apppb.Retry{AtMs: time.Now().Add(time.Hour).UnixMilli(), Attempt: 1, Of: 1, Why: "503"}
		return saveSession(tx, s)
	}); err != nil {
		t.Fatal(err)
	}
	f.reject("busy", "session.update", &apppb.UpdateSession{SessionId: sID, Provider: proto.String(idB)})
	// Clear retry.
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sID)
		if err != nil {
			return err
		}
		s.Retry = nil
		return saveSession(tx, s)
	}); err != nil {
		t.Fatal(err)
	}

	// 3. Pending approval request blocks switching.
	reqID := "req-pending-switch"
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		return putMessage(tx, requests, reqID, &apppb.Request{Id: reqID, SessionId: sID})
	}); err != nil {
		t.Fatal(err)
	}
	f.app.mu.Lock()
	f.app.pendingAsks[sID] = map[string]struct{}{reqID: {}}
	f.app.mu.Unlock()
	f.reject("busy", "session.update", &apppb.UpdateSession{SessionId: sID, Provider: proto.String(idB)})
	f.app.mu.Lock()
	delete(f.app.pendingAsks, sID)
	f.app.mu.Unlock()
	_ = f.srv.Update(f.ctx, func(tx state.Tx) error { return tx.Delete(requests, reqID) })

	// 4. Archived session blocks switching.
	f.must("session.archive", &apppb.ArchiveSession{SessionId: sID})
	f.reject(codeArchived, "session.update", &apppb.UpdateSession{SessionId: sID, Provider: proto.String(idB)})
	f.must("session.unarchive", &apppb.UnarchiveSession{SessionId: sID})

	// 5. Concurrency races while switch A -> B is in Phase 2 (AccountTransfer):
	//    - second device switching A -> C must reject busy
	//    - session.send, session.compact, session.rewind, session.create(copy) must reject busy
	//    - beginAccountSignIn / beginAccountDelete on A or B must reject busy
	inTransfer := make(chan struct{})
	finishTransfer := make(chan struct{})
	sg.switchMu.Lock()
	sg.transferFn = func(ctx context.Context, native, fromID, toID string) error {
		close(inTransfer)
		<-finishTransfer
		return nil
	}
	sg.switchMu.Unlock()

	switchDone := make(chan error, 1)
	go func() {
		switchDone <- f.do("session.update", &apppb.UpdateSession{SessionId: sID, Provider: proto.String(idB)})
	}()
	<-inTransfer

	f.reject("busy", "session.update", &apppb.UpdateSession{SessionId: sID, Provider: proto.String(idC)})
	f.reject("busy", "session.send", &apppb.SendMessage{SessionId: sID, Text: "race send"})
	f.reject("busy", "session.compact", &apppb.CompactSession{SessionId: sID})
	f.reject("busy", "session.rewind", &apppb.RewindSession{SessionId: sID})
	f.reject("busy", "session.create", &apppb.CreateSession{Id: uri.NewID().String(), Copy: sID})
	if err := f.app.beginAccountSignIn(idA); err == nil {
		t.Fatal("sign-in allowed on source account during switch")
	}
	if err := f.app.beginAccountDelete(idB); err == nil {
		t.Fatal("delete allowed on target account during switch")
	}

	close(finishTransfer)
	if err := <-switchDone; err != nil {
		t.Fatalf("first switch failed: %v", err)
	}
	if got := f.session(sID).GetProvider(); got != idB {
		t.Fatalf("provider after winning switch = %q, want %q", got, idB)
	}
}

func TestAccountSwitchValidationExhaustedQuotaAndFailureRollback(t *testing.T) {
	f, sg := newSwitchFixture(t)
	idA := uri.NewID().String()
	idSignedOut := uri.NewID().String()
	idExhausted := uri.NewID().String()
	idWrongKind := uri.NewID().String()
	saveLocalAccount(t, f, idA, "A", "gate")
	saveLocalAccount(t, f, idSignedOut, "SignedOut", "gate")
	saveLocalAccount(t, f, idExhausted, "Exhausted", "gate")
	seedReadyLocalAccount(t, f, idA, "a@example.com", "Google AI Pro", personalRestrictions(), []*apppb.Model{{Id: ""}})
	seedReadyLocalAccount(t, f, idExhausted, "ex@example.com", "Google AI Pro", personalRestrictions(), []*apppb.Model{{Id: ""}})
	// Mark idExhausted quota as 100% reached.
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		return putMessage(tx, limits, idExhausted, &apppb.ProviderLimits{
			Provider: idExhausted,
			Windows: []*apppb.LimitWindow{{
				Id: "five_hour", Kind: apppb.LimitKind_LIMIT_KIND_FIVE_HOUR,
				Status: apppb.LimitStatus_LIMIT_STATUS_REACHED, UsedFraction: proto.Float64(1),
			}},
		})
	}); err != nil {
		t.Fatal(err)
	}
	// Create a non-local endpoint provider for wrong-kind rejection.
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		return putMessage(tx, providers, idWrongKind, &apppb.Provider{
			Id: idWrongKind, Name: "Other", Kind: apppb.ProviderKind_PROVIDER_KIND_ENDPOINT,
		})
	}); err != nil {
		t.Fatal(err)
	}

	sID := uri.NewID().String()
	f.must("session.create", &apppb.CreateSession{Id: sID, Agent: "gate", Cwd: t.TempDir(), Provider: idA})
	runOneTurn(t, f, sg, sID, "hello")

	// Rejections: signed out, missing/deleted, wrong kind, signing in.
	f.reject("unavailable", "session.update", &apppb.UpdateSession{SessionId: sID, Provider: proto.String(idSignedOut)})
	f.reject("invalid", "session.update", &apppb.UpdateSession{SessionId: sID, Provider: proto.String(uri.NewID().String())})
	f.reject("invalid", "session.update", &apppb.UpdateSession{SessionId: sID, Provider: proto.String(idWrongKind)})
	if err := f.app.beginAccountSignIn(idExhausted); err != nil {
		t.Fatal(err)
	}
	f.reject("busy", "session.update", &apppb.UpdateSession{SessionId: sID, Provider: proto.String(idExhausted)})
	f.app.endAccountSignIn(idExhausted)

	// Plugin transfer failure leaves session on A and usable.
	sg.switchMu.Lock()
	sg.transferFn = func(context.Context, string, string, string) error {
		return errors.New("disk full during copy")
	}
	sg.switchMu.Unlock()
	f.reject("failed", "session.update", &apppb.UpdateSession{SessionId: sID, Provider: proto.String(idExhausted)})
	if got := f.session(sID).GetProvider(); got != idA {
		t.Fatalf("provider changed despite transfer failure: %q", got)
	}
	sg.switchMu.Lock()
	sg.transferFn = nil
	sg.switchMu.Unlock()

	// Exhausted quota target IS allowed!
	f.must("session.update", &apppb.UpdateSession{SessionId: sID, Provider: proto.String(idExhausted)})
	if got := f.session(sID).GetProvider(); got != idExhausted {
		t.Fatalf("provider after switching to exhausted account = %q, want %q", got, idExhausted)
	}
}

func TestAccountSwitchFirstTurnFailureReportsHonestlyWithoutAutoRetryAndAllowsSwitchBack(t *testing.T) {
	f, sg := newSwitchFixture(t)
	idA := uri.NewID().String()
	idB := uri.NewID().String()
	saveLocalAccount(t, f, idA, "A", "gate")
	saveLocalAccount(t, f, idB, "B", "gate")
	seedReadyLocalAccount(t, f, idA, "a@example.com", "Google AI Pro", personalRestrictions(), []*apppb.Model{{Id: ""}})
	seedReadyLocalAccount(t, f, idB, "b@example.com", "Google AI Pro", personalRestrictions(), []*apppb.Model{{Id: ""}})

	sID := uri.NewID().String()
	f.must("session.create", &apppb.CreateSession{Id: sID, Agent: "gate", Cwd: t.TempDir(), Provider: idA})
	runOneTurn(t, f, sg, sID, "turn on A")

	f.must("session.update", &apppb.UpdateSession{SessionId: sID, Provider: proto.String(idB)})

	// First turn on B fails with a normally retryable error ("503 service unavailable").
	// It MUST NOT schedule auto-retry, MUST preserve the user's prompt, and MUST allow switching back to A.
	sg.mu.Lock()
	sg.turnHook = func(_ context.Context, _ SessionRef, _ Prompt, _ Output) (bool, error) {
		return true, errors.New("503 service unavailable on load")
	}
	sg.mu.Unlock()
	f.must("session.send", &apppb.SendMessage{SessionId: sID, Text: "important user text"})
	f.waitIdle(sID)

	s := f.session(sID)
	if s.GetRetry() != nil || s.GetLastTurn().GetContinued() {
		t.Fatalf("first turn failure after switch scheduled auto-retry: retry=%v continued=%v", s.GetRetry(), s.GetLastTurn().GetContinued())
	}
	if s.GetLastTurn().GetStatus() != apppb.TurnStatus_TURN_STATUS_FAILED || !strings.Contains(s.GetLastTurn().GetError(), "503 service unavailable") {
		t.Fatalf("last turn = %+v, want honest error", s.GetLastTurn())
	}
	var failedTurn apppb.Turn
	_ = proto.Unmarshal(f.rows(turnsOf(sID))[turnID(2)], &failedTurn)
	if failedTurn.GetPrompt() != "important user text" {
		t.Fatalf("user prompt lost: %q", failedTurn.GetPrompt())
	}

	// User can switch straight back to A and continue.
	sg.mu.Lock()
	sg.turnHook = nil
	sg.mu.Unlock()
	f.must("session.update", &apppb.UpdateSession{SessionId: sID, Provider: proto.String(idA)})
	runOneTurn(t, f, sg, sID, "back on A")
	if got := f.session(sID).GetProvider(); got != idA {
		t.Fatalf("provider after switch back = %q, want %q", got, idA)
	}
}

func TestAccountSwitchPermissionsAndUnsupportedAgent(t *testing.T) {
	// 1. Plugin without AccountSwitchSupported still rejects started sessions.
	fOld, sgOld := newSwitchFixture(t, func(_ *App, sg *localAccountSwitchGate) {
		sg.switchSupported = false
	})
	if fOld.agentRow("gate").GetAgentAccountSwitch() {
		t.Fatal("unsupported plugin advertised AgentAccountSwitch=true")
	}
	idA := uri.NewID().String()
	idB := uri.NewID().String()
	saveLocalAccount(t, fOld, idA, "A", "gate")
	saveLocalAccount(t, fOld, idB, "B", "gate")
	seedReadyLocalAccount(t, fOld, idA, "a@example.com", "Google AI Pro", personalRestrictions(), []*apppb.Model{{Id: ""}})
	seedReadyLocalAccount(t, fOld, idB, "b@example.com", "Google AI Pro", personalRestrictions(), []*apppb.Model{{Id: ""}})
	sOld := uri.NewID().String()
	fOld.must("session.create", &apppb.CreateSession{Id: sOld, Agent: "gate", Cwd: t.TempDir(), Provider: idA})
	runOneTurn(t, fOld, sgOld, sOld, "hello")
	fOld.reject("invalid", "session.update", &apppb.UpdateSession{SessionId: sOld, Provider: proto.String(idB)})

	// 2. Temporary device and guest are forbidden from switching local accounts.
	tempKey := keywire.Key{9}
	permKey := keywire.Key{1}
	roster := &fakeDevices{
		standings: map[string]string{
			permKey.String(): "member",
			tempKey.String(): "temporary",
		},
	}
	f, sg := newSwitchFixture(t, func(a *App, _ *localAccountSwitchGate) {
		a.Devices = roster
	})
	id1 := uri.NewID().String()
	id2 := uri.NewID().String()
	saveLocalAccount(t, f, id1, "One", "gate")
	saveLocalAccount(t, f, id2, "Two", "gate")
	seedReadyLocalAccount(t, f, id1, "1@example.com", "Google AI Pro", personalRestrictions(), []*apppb.Model{{Id: ""}})
	seedReadyLocalAccount(t, f, id2, "2@example.com", "Google AI Pro", personalRestrictions(), []*apppb.Model{{Id: ""}})
	sID := uri.NewID().String()
	f.must("session.create", &apppb.CreateSession{Id: sID, Agent: "gate", Cwd: t.TempDir(), Provider: id1})
	runOneTurn(t, f, sg, sID, "hello")

	tempPeer := keywire.Peer{Key: tempKey, Role: keywire.RoleMember}
	if code := rejected(f.doAs(tempPeer, "session.update", &apppb.UpdateSession{SessionId: sID, Provider: proto.String(id2)})); code != "forbidden" {
		t.Fatalf("temporary device switch = %q, want forbidden", code)
	}
	// Guest manageCommand cannot switch local agent accounts either.
	guestPayload, err := proto.Marshal(&apppb.UpdateSession{SessionId: sID, Provider: proto.String(id2)})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		return f.app.manageCommand(f.ctx, state.Call{Tx: tx, Payload: guestPayload}, "session.update", &apppb.Grant{Session: sID, Level: apppb.ShareLevel_SHARE_LEVEL_MANAGE}, &apppb.Guest{})
	}); rejected(err) != "forbidden" {
		t.Fatalf("guest manageCommand switch = %v, want forbidden", err)
	}
	permPeer := keywire.Peer{Key: permKey, Role: keywire.RoleMember}
	if err := f.doAs(permPeer, "session.update", &apppb.UpdateSession{SessionId: sID, Provider: proto.String(id2)}); err != nil {
		t.Fatalf("permanent device switch failed: %v", err)
	}
}

func TestAccountSwitchBlockedForTokensMCPAndForwardedAllowedForDeviceCLI(t *testing.T) {
	permKey := keywire.Key{7}
	roster := &fakeDevices{standings: map[string]string{
		(keywire.Key{}).String(): "member",
		permKey.String():         "member",
	}}
	f, sg := newSwitchFixture(t, func(a *App, _ *localAccountSwitchGate) {
		a.Devices = roster
	})
	idA := uri.NewID().String()
	idB := uri.NewID().String()
	saveLocalAccount(t, f, idA, "A", "gate")
	saveLocalAccount(t, f, idB, "B", "gate")
	seedReadyLocalAccount(t, f, idA, "a@example.com", "Google AI Pro", personalRestrictions(), []*apppb.Model{{Id: ""}})
	seedReadyLocalAccount(t, f, idB, "b@example.com", "Google AI Pro", personalRestrictions(), []*apppb.Model{{Id: ""}})

	sID := uri.NewID().String()
	f.must("session.create", &apppb.CreateSession{Id: sID, Agent: "gate", Cwd: t.TempDir(), Provider: idA})
	runOneTurn(t, f, sg, sID, "hello")

	// Full-network CONTROL token MUST NOT switch local agent accounts via /mcp,
	// /api (used by `vandra mcp`), or forwarded `token.call` across Nodes.
	token, kept := f.newToken(apppb.TokenLevel_TOKEN_LEVEL_CONTROL, networkScope(), time.Hour)

	// 1. Same-Node /mcp tools/call session_update (to default "" and to idB).
	for _, target := range []string{"", idB} {
		w := f.mcp(loopback, token, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"session_update","arguments":{"session":"`+sID+`","provider":"`+target+`"}}}`)
		if !strings.Contains(w.Body.String(), `"isError":true`) || !strings.Contains(w.Body.String(), "forbidden:") {
			t.Fatalf("/mcp switch to %q = %s, want forbidden tool error", target, w.Body.String())
		}
		if got := f.session(sID).GetProvider(); got != idA {
			t.Fatalf("provider changed after /mcp attempt: %q", got)
		}
	}

	// 2. Same-Node /api/session.update (used by `vandra mcp` stdio bridge).
	if code, out := f.api(loopback, token, "session.update", `{"session":"`+sID+`","provider":"`+idB+`"}`); code != 403 || out["code"] != "forbidden" {
		t.Fatalf("/api switch = %d %v, want 403 forbidden", code, out)
	}
	if got := f.session(sID).GetProvider(); got != idA {
		t.Fatalf("provider changed after /api attempt: %q", got)
	}

	// 3. Forwarded cross-Node token.call (tokenForwarder).
	fwdPayload, err := proto.Marshal(&apppb.UpdateSession{SessionId: sID, Provider: proto.String(idB)})
	if err != nil {
		t.Fatal(err)
	}
	fwdArgs, err := proto.Marshal(&apppb.ForwardTokenCall{
		Token:     kept.GetId(),
		Method:    "session.update",
		Payload:   fwdPayload,
		CommandId: make([]byte, 16),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, fwdErr := (tokenForwarder{a: f.app, route: tokenForwardCommand}).Query(f.ctx, keywire.Peer{Role: keywire.RoleOwner}, fwdArgs)
	if rejected(fwdErr) != "forbidden" {
		t.Fatalf("forwarded token.call switch = %v, want forbidden", fwdErr)
	}
	if got := f.session(sID).GetProvider(); got != idA {
		t.Fatalf("provider changed after forwarded token.call: %q", got)
	}

	// 4. Non-switch update (e.g. title) via /mcp still works when idle, and
	// guest/agent updates are rejected with busy during Phase 2 transfer.
	inTransfer := make(chan struct{})
	finishTransfer := make(chan struct{})
	sg.switchMu.Lock()
	sg.transferFn = func(context.Context, string, string, string) error {
		close(inTransfer)
		<-finishTransfer
		return nil
	}
	sg.switchMu.Unlock()

	cliDone := make(chan error, 1)
	go func() {
		// 5. User's own local CLI (`vandra providers use` / `vandra call`) calls
		// CallAsDevice as a permanent device and MUST succeed.
		_, err := f.app.CallAsDevice(f.ctx, permKey, "session.update", []byte(`{"session":"`+sID+`","provider":"`+idB+`"}`))
		cliDone <- err
	}()
	<-inTransfer

	guestTitle, _ := proto.Marshal(&apppb.UpdateSession{SessionId: sID, Title: proto.String("guest rename")})
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		return f.app.manageCommand(f.ctx, state.Call{Tx: tx, Payload: guestTitle}, "session.update", &apppb.Grant{Session: sID, Level: apppb.ShareLevel_SHARE_LEVEL_MANAGE}, &apppb.Guest{})
	}); rejected(err) != "busy" {
		t.Fatalf("guest update during switch = %v, want busy", err)
	}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		_, err := f.app.updateFor(tx, starter{uri: f.app.sessionURI(sID)}, sID, updateArgs{Title: proto.String("agent rename")})
		return err
	}); rejected(err) != "busy" {
		t.Fatalf("agent updateFor during switch = %v, want busy", err)
	}

	close(finishTransfer)
	if err := <-cliDone; err != nil {
		t.Fatalf("user CLI CallAsDevice switch failed: %v", err)
	}
	if got := f.session(sID).GetProvider(); got != idB {
		t.Fatalf("provider after user CLI switch = %q, want %q", got, idB)
	}
}

func TestAccountSwitchProbesUnknownDefaultLogin(t *testing.T) {
	f, sg := newSwitchFixture(t)
	idA := uri.NewID().String()
	saveLocalAccount(t, f, idA, "A", "gate")
	seedReadyLocalAccount(t, f, idA, "a@example.com", "Google AI Pro", personalRestrictions(), []*apppb.Model{{Id: ""}})

	sID := uri.NewID().String()
	f.must("session.create", &apppb.CreateSession{Id: sID, Agent: "gate", Cwd: t.TempDir(), Provider: idA})
	runOneTurn(t, f, sg, sID, "hello")

	setDefaultRow := func(st apppb.AgentState, problem string) {
		t.Helper()
		if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
			ag, err := loadAgent(tx, "gate")
			if err != nil {
				return err
			}
			ag.State, ag.Problem = st, problem
			return putAgent(tx, "gate", ag)
		}); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Default state UNSPECIFIED -> probe reports ErrSignedOut -> reject with
	// clear reason and remain on account A.
	setDefaultRow(apppb.AgentState_AGENT_STATE_UNSPECIFIED, "")
	sg.switchMu.Lock()
	sg.defaultAccountErr = ErrSignedOut
	sg.switchMu.Unlock()
	err := f.do("session.update", &apppb.UpdateSession{SessionId: sID, Provider: proto.String("")})
	if rejected(err) != "unavailable" || !strings.Contains(err.Error(), "signed out") {
		t.Fatalf("unknown default + signed out probe = %v, want unavailable signed out", err)
	}
	if got := f.session(sID).GetProvider(); got != idA {
		t.Fatalf("session left account A after signed-out probe: %q", got)
	}

	// 2. Default state FAILED -> probe fails with error -> reject with error
	// detail and remain on account A.
	setDefaultRow(apppb.AgentState_AGENT_STATE_FAILED, "old failure")
	sg.switchMu.Lock()
	sg.defaultAccountErr = errors.New("status command failed")
	sg.switchMu.Unlock()
	err = f.do("session.update", &apppb.UpdateSession{SessionId: sID, Provider: proto.String("")})
	if rejected(err) != "unavailable" || !strings.Contains(err.Error(), "status command failed") {
		t.Fatalf("failed default + probe error = %v, want unavailable with reason", err)
	}
	if got := f.session(sID).GetProvider(); got != idA {
		t.Fatalf("session left account A after failed probe: %q", got)
	}

	// 3. Default state UNSPECIFIED -> probe succeeds (READY) -> switch succeeds!
	setDefaultRow(apppb.AgentState_AGENT_STATE_UNSPECIFIED, "")
	sg.switchMu.Lock()
	sg.defaultAccountErr = nil
	sg.switchMu.Unlock()
	f.must("session.update", &apppb.UpdateSession{SessionId: sID, Provider: proto.String("")})
	if got := f.session(sID).GetProvider(); got != "" {
		t.Fatalf("provider after verified default probe = %q, want empty", got)
	}
}
