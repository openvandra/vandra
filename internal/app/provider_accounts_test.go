package app

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// localAccountGate is a fake Agent implementing AgentAccounts, PlanReader,
// Modeled, Accounted, Restricting, Compactor, Forking, and PermissionChanger
// so Commit 4's Node logic can be tested without any real agy binary or login.
type localAccountGate struct {
	*gate

	mu sync.Mutex

	supported       bool
	defaultModels   []*apppb.Model
	defaultAccount  *apppb.AgentAccount
	defaultRestrict *apppb.AgentRestrictions
	defaultPlanFn   func(ctx context.Context, afterTurn bool) ([]*apppb.LimitWindow, error)
	accountPlanFn   func(ctx context.Context, p *Provider, afterTurn bool) ([]*apppb.LimitWindow, error)
	probeFn         func(ctx context.Context, providerID string, discover bool) (*apppb.PluginAccountProbeResult, error)
	signInFn        func(ctx context.Context, providerID, expectedEmail string, challenge func(context.Context, SignInChallenge) (string, error)) (*apppb.PluginAccountSignInResult, error)
	turnHook        func(ctx context.Context, s SessionRef, p Prompt, out Output) (handled bool, err error)

	modelReads    []string
	modelReadHook func(context.Context) ([]*apppb.Model, error)
	turnProviders []string // "" for default, provider.ID for added account
	permProviders []string
	deleted       []string
	probed        []string
	past          []Past
}

func newLocalAccountGate(g *gate) *localAccountGate {
	return &localAccountGate{
		gate:          g,
		supported:     true,
		defaultModels: []*apppb.Model{{Id: ""}, {Id: "default-only-model", Name: "Default Only", Efforts: []*apppb.Effort{{Id: "low"}, {Id: "high"}}}},
		defaultAccount: &apppb.AgentAccount{
			Label: "Google AI Pro",
			Email: "default@example.com",
		},
		defaultRestrict: &apppb.AgentRestrictions{
			Restricted: true,
			Allowed:    []apppb.AgentUse{apppb.AgentUse_AGENT_USE_PERSON, apppb.AgentUse_AGENT_USE_AGENT, apppb.AgentUse_AGENT_USE_SCHEDULED},
		},
	}
}

func (a *localAccountGate) AgentAccounts() bool { return a.supported }

func (a *localAccountGate) Models(context.Context) ([]*apppb.Model, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return proto.CloneOf(&apppb.PluginModels{Models: a.defaultModels}).GetModels(), nil
}

func (a *localAccountGate) Account(context.Context) (*apppb.AgentAccount, *apppb.AgentRestrictions, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.defaultAccount, a.defaultRestrict, nil
}

func (a *localAccountGate) RestrictsUses() {}

func (a *localAccountGate) Forks() {}

func (a *localAccountGate) PrepareRewind(SessionRef) error { return nil }

func (a *localAccountGate) Compact(ctx context.Context, s SessionRef, out Output) error {
	return a.Turn(ctx, s, Prompt{Text: "/compact"}, out)
}

func (a *localAccountGate) SetPermission(_ context.Context, s SessionRef) error {
	a.mu.Lock()
	a.permProviders = append(a.permProviders, providerID(s.Provider))
	a.mu.Unlock()
	return nil
}

func (a *localAccountGate) History(context.Context, int) ([]Past, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.past), nil
}

func (a *localAccountGate) Turn(ctx context.Context, s SessionRef, p Prompt, out Output) error {
	a.mu.Lock()
	a.turnProviders = append(a.turnProviders, providerID(s.Provider))
	hook := a.turnHook
	a.mu.Unlock()
	if hook != nil {
		if handled, err := hook(ctx, s, p, out); handled {
			return err
		}
	}
	return a.gate.Turn(ctx, s, p, out)
}

func (a *localAccountGate) PlanLimits(ctx context.Context, afterTurn bool) ([]*apppb.LimitWindow, error) {
	a.mu.Lock()
	fn := a.defaultPlanFn
	a.mu.Unlock()
	if fn != nil {
		return fn(ctx, afterTurn)
	}
	return nil, nil
}

func (a *localAccountGate) AccountPlanLimits(ctx context.Context, p *Provider, afterTurn bool) ([]*apppb.LimitWindow, error) {
	a.mu.Lock()
	fn := a.accountPlanFn
	a.mu.Unlock()
	if fn != nil {
		return fn(ctx, p, afterTurn)
	}
	return nil, nil
}

func (a *localAccountGate) AccountProbe(ctx context.Context, providerID string, discover bool) (*apppb.PluginAccountProbeResult, error) {
	a.mu.Lock()
	a.probed = append(a.probed, providerID)
	fn := a.probeFn
	a.mu.Unlock()
	if fn != nil {
		return fn(ctx, providerID, discover)
	}
	return &apppb.PluginAccountProbeResult{SignedOut: true}, nil
}

func (a *localAccountGate) AccountSignIn(ctx context.Context, providerID, expectedEmail string, challenge func(context.Context, SignInChallenge) (string, error)) (*apppb.PluginAccountSignInResult, error) {
	a.mu.Lock()
	fn := a.signInFn
	a.mu.Unlock()
	if fn != nil {
		return fn(ctx, providerID, expectedEmail, challenge)
	}
	return &apppb.PluginAccountSignInResult{Problem: "sign-in failed"}, nil
}

func (a *localAccountGate) AccountDelete(_ context.Context, providerID string) error {
	a.mu.Lock()
	a.deleted = append(a.deleted, providerID)
	a.mu.Unlock()
	return nil
}

func (a *localAccountGate) recordedTurnProviders() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.turnProviders)
}

func (a *localAccountGate) clearTurnProviders() {
	a.mu.Lock()
	a.turnProviders = nil
	a.mu.Unlock()
}

// fakeSignInChannel implements state.Channel in memory for provider.signIn tests.
type fakeSignInChannel struct {
	sent  chan []byte
	recvd chan []byte
}

func newFakeSignInChannel() *fakeSignInChannel {
	return &fakeSignInChannel{
		sent:  make(chan []byte, 4),
		recvd: make(chan []byte, 4),
	}
}

func (c *fakeSignInChannel) Send(ctx context.Context, b []byte) error {
	select {
	case c.sent <- slices.Clone(b):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *fakeSignInChannel) Recv(ctx context.Context) ([]byte, error) {
	select {
	case b := <-c.recvd:
		return b, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *fakeSignInChannel) Close() error { return nil }

func (c *fakeSignInChannel) nextEvent(t *testing.T) *apppb.ProviderSignInEvent {
	t.Helper()
	select {
	case b := <-c.sent:
		ev := &apppb.ProviderSignInEvent{}
		if err := proto.Unmarshal(b, ev); err != nil {
			t.Fatal(err)
		}
		return ev
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for ProviderSignInEvent")
		return nil
	}
}

func newLocalAccountFixture(t *testing.T, configure ...func(*App, *localAccountGate)) (*fixture, *localAccountGate) {
	t.Helper()
	var lg *localAccountGate
	f := newFixtureWith(t, func(g *gate) Agent {
		lg = newLocalAccountGate(g)
		return lg
	}, func(a *App) {
		a.Secrets = filepath.Join(t.TempDir(), "secrets")
		for _, fn := range configure {
			fn(a, lg)
		}
	})
	// Wait until App.Run has published agents and initialized runCtx.
	f.eventually("app startup", func() bool {
		f.app.mu.Lock()
		ready := f.app.runCtx != nil
		f.app.mu.Unlock()
		return ready && f.agentRow("gate") != nil
	})
	return f, lg
}

func saveLocalAccount(t *testing.T, f *fixture, id, name, agent string) {
	t.Helper()
	f.must("provider.save", &apppb.SaveProvider{
		Id:    id,
		Name:  name,
		Kind:  apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT,
		Local: true,
		Agent: agent,
	})
}

func seedReadyLocalAccount(t *testing.T, f *fixture, id, email, label string, restrictions *apppb.AgentRestrictions, models []*apppb.Model) *apppb.Provider {
	t.Helper()
	var out *apppb.Provider
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		p, err := loadProvider(tx, id)
		if err != nil {
			return err
		}
		p.State = apppb.AgentState_AGENT_STATE_READY
		p.Account = &apppb.AgentAccount{Email: email, Label: label}
		p.Restrictions = restrictions
		p.AccountModels = models
		p.UpdatedMs++
		out = proto.CloneOf(p)
		return putMessage(tx, providers, id, p)
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

// setDefaultModels updates the agent's own catalog through offerLoop so an
// asynchronous startup account probe refresh cannot overwrite a test's list.
func setDefaultModels(t *testing.T, f *fixture, g *localAccountGate, list []*apppb.Model) {
	t.Helper()
	cloned := proto.CloneOf(&apppb.PluginModels{Models: list}).GetModels()
	g.mu.Lock()
	g.defaultModels = cloned
	g.mu.Unlock()
	f.app.gens.refresh("gate")
	want := f.app.withFamilies(bounded(proto.CloneOf(&apppb.PluginModels{Models: list}).GetModels()))
	f.eventually("default models", func() bool {
		return modelsEqual(f.agentRow("gate").GetModels(), want)
	})
}

// readyLocalAccountProbe keeps an asynchronous startup probeLocalAccounts from
// marking a freshly saved test account signed out without touching its models.
func readyLocalAccountProbe(email, label string) func(context.Context, string, bool) (*apppb.PluginAccountProbeResult, error) {
	return func(context.Context, string, bool) (*apppb.PluginAccountProbeResult, error) {
		return &apppb.PluginAccountProbeResult{Account: &apppb.AgentAccount{Email: email, Label: label}}, nil
	}
}

func loadProviderRow(t *testing.T, f *fixture, id string) *apppb.Provider {
	t.Helper()
	b, ok := f.rows(providers)[id]
	if !ok {
		return nil
	}
	p := &apppb.Provider{}
	if err := proto.Unmarshal(b, p); err != nil {
		t.Fatal(err)
	}
	return p
}

func personalRestrictions() *apppb.AgentRestrictions {
	return &apppb.AgentRestrictions{
		Restricted: true,
		Allowed: []apppb.AgentUse{
			apppb.AgentUse_AGENT_USE_PERSON,
			apppb.AgentUse_AGENT_USE_AGENT,
			apppb.AgentUse_AGENT_USE_SCHEDULED,
		},
		Reason: "Personal entitlements cannot serve as a model proxy or be shared with guests.",
	}
}

func TestLocalAccountCRUDRenamePreservesStateAndEnforcesCaps(t *testing.T) {
	f, _ := newLocalAccountFixture(t)
	if !f.agentRow("gate").GetAgentAccounts() {
		t.Fatal("agent row did not publish agent_accounts=true")
	}

	// Reject malformed local account saves.
	badID := uri.NewID().String()
	for _, tc := range []struct {
		name string
		m    *apppb.SaveProvider
	}{
		{"not local", &apppb.SaveProvider{Id: badID, Name: "A", Kind: apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT, Agent: "gate"}},
		{"with secret", &apppb.SaveProvider{Id: badID, Name: "A", Kind: apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT, Local: true, Agent: "gate", Secret: "sk-secret"}},
		{"with no_key", &apppb.SaveProvider{Id: badID, Name: "A", Kind: apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT, Local: true, Agent: "gate", NoKey: true}},
		{"with dialects", &apppb.SaveProvider{Id: badID, Name: "A", Kind: apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT, Local: true, Agent: "gate", Dialects: []string{"anthropic.messages"}}},
		{"unknown agent", &apppb.SaveProvider{Id: badID, Name: "A", Kind: apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT, Local: true, Agent: "other"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.reject("invalid", "provider.save", tc.m)
		})
	}

	// Create local account, seed state + limits + plan-login, then rename.
	acct1 := uri.NewID().String()
	saveLocalAccount(t, f, acct1, "Work", "gate")
	p0 := loadProviderRow(t, f, acct1)
	if p0.GetState() != apppb.AgentState_AGENT_STATE_SIGNED_OUT || p0.GetKeyVersion() == "" || p0.GetAgent() != "gate" {
		t.Fatalf("initial row = %+v", p0)
	}
	wantModels := []*apppb.Model{{Id: "acct-model", Name: "Acct Model", Efforts: []*apppb.Effort{{Id: "high"}}}}
	seeded := seedReadyLocalAccount(t, f, acct1, "work@example.com", "Google AI Pro", personalRestrictions(), wantModels)
	used := 0.35
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		if err := putMessage(tx, limits, acct1, &apppb.ProviderLimits{
			Provider: acct1,
			Windows:  []*apppb.LimitWindow{{Id: "w1", Label: "5h", Kind: apppb.LimitKind_LIMIT_KIND_FIVE_HOUR, UsedFraction: &used, Agent: "gate", ObservedAtMs: time.Now().UnixMilli()}},
		}); err != nil {
			return err
		}
		return putMessage(tx, sharePrivate, planLoginKey+acct1, &apppb.PlanLogin{Status: apppb.PlanLogin_valid, ObservedAtMs: time.Now().UnixMilli()})
	}); err != nil {
		t.Fatal(err)
	}

	// Rename must keep agent, account, state, restrictions, models, key_version, limits, and plan-login.
	saveLocalAccount(t, f, acct1, "Work Renamed", "gate")
	renamed := loadProviderRow(t, f, acct1)
	if renamed.GetName() != "Work Renamed" ||
		renamed.GetAgent() != "gate" ||
		renamed.GetState() != apppb.AgentState_AGENT_STATE_READY ||
		renamed.GetKeyVersion() != seeded.GetKeyVersion() ||
		!proto.Equal(renamed.GetAccount(), seeded.GetAccount()) ||
		!proto.Equal(renamed.GetRestrictions(), seeded.GetRestrictions()) ||
		len(renamed.GetAccountModels()) != 1 || renamed.GetAccountModels()[0].GetId() != "acct-model" {
		t.Fatalf("rename clobbered account metadata: %+v", renamed)
	}
	if f.rows(limits)[acct1] == nil {
		t.Fatal("rename wiped limits/<id>")
	}
	if f.rows(sharePrivate)[planLoginKey+acct1] == nil {
		t.Fatal("rename wiped plan-login/<id>")
	}

	// Cannot change kind (from or to AGENT_ACCOUNT) or change agent.
	f.reject("invalid", "provider.save", &apppb.SaveProvider{
		Id: acct1, Name: "Switch", Kind: apppb.ProviderKind_PROVIDER_KIND_ACCOUNT, Secret: "sk-ant-oat01-0000000000000000", Local: true,
	})
	f.reject("invalid", "provider.save", &apppb.SaveProvider{
		Id: acct1, Name: "SwitchAgent", Kind: apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT, Local: true, Agent: "other",
	})
	epID := uri.NewID().String()
	f.must("provider.save", &apppb.SaveProvider{
		Id: epID, Name: "EP", Kind: apppb.ProviderKind_PROVIDER_KIND_ENDPOINT,
		Target:   manualTarget("https://relay.example/", apppb.BaseMode_BASE_MODE_ROOT),
		Dialects: []string{"anthropic.messages"}, Secret: "sk-test-0000000000000000", Local: true,
	})
	f.reject("invalid", "provider.save", &apppb.SaveProvider{
		Id: epID, Name: "TurnIntoAcct", Kind: apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT, Local: true, Agent: "gate",
	})

	// Adding a 9th local account succeeds (no per-agent account cap).
	for i := 2; i <= 9; i++ {
		saveLocalAccount(t, f, uri.NewID().String(), "Acct-"+strconv.Itoa(i), "gate")
	}

	// Global maxProviders (32) excludes local agent accounts: 1 endpoint already
	// exists, so 31 more endpoints succeed alongside the 9 local accounts, while
	// a 33rd endpoint is still rejected.
	for i := 2; i <= maxProviders; i++ {
		f.must("provider.save", &apppb.SaveProvider{
			Id: uri.NewID().String(), Name: "EP", Kind: apppb.ProviderKind_PROVIDER_KIND_ENDPOINT,
			Target:   manualTarget("https://relay.example/", apppb.BaseMode_BASE_MODE_ROOT),
			Dialects: []string{"anthropic.messages"}, Secret: "sk-test-0000000000000000", Local: true,
		})
	}
	f.reject("invalid", "provider.save", &apppb.SaveProvider{
		Id: uri.NewID().String(), Name: "33rd", Kind: apppb.ProviderKind_PROVIDER_KIND_ENDPOINT,
		Target:   manualTarget("https://relay.example/", apppb.BaseMode_BASE_MODE_ROOT),
		Dialects: []string{"anthropic.messages"}, Secret: "sk-test-0000000000000000", Local: true,
	})
	// Local agent accounts can still be added when maxProviders endpoints exist.
	saveLocalAccount(t, f, uri.NewID().String(), "Acct-10", "gate")
}

func TestLocalAccountRefusedByMoveSyncPoolBridgeExit(t *testing.T) {
	f, _ := newLocalAccountFixture(t)
	acctID := uri.NewID().String()
	saveLocalAccount(t, f, acctID, "LocalA", "gate")
	seedReadyLocalAccount(t, f, acctID, "a@example.com", "Google AI Pro", personalRestrictions(), nil)

	// 1) MovedFrom pre-check rejects moving a local agent account or moving into one.
	f.reject("invalid", "provider.save", &apppb.SaveProvider{
		Id: uri.NewID().String(), MovedFrom: acctID, Name: "Moved",
		Kind: apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT, Local: true, Agent: "gate",
	})
	f.reject("invalid", "provider.save", &apppb.SaveProvider{
		Id: uri.NewID().String(), MovedFrom: acctID, Name: "MovedEP",
		Kind: apppb.ProviderKind_PROVIDER_KIND_ENDPOINT, Target: manualTarget("https://relay.example/", apppb.BaseMode_BASE_MODE_ROOT),
		Dialects: []string{"anthropic.messages"}, Secret: "sk-test-0000000000000000",
	})
	epID := uri.NewID().String()
	f.must("provider.save", &apppb.SaveProvider{
		Id: epID, Name: "EP", Kind: apppb.ProviderKind_PROVIDER_KIND_ENDPOINT,
		Target: manualTarget("https://relay.example/", apppb.BaseMode_BASE_MODE_ROOT), Dialects: []string{"anthropic.messages"}, Secret: "sk-test-0000000000000000",
	})
	f.reject("invalid", "provider.save", &apppb.SaveProvider{
		Id: uri.NewID().String(), MovedFrom: epID, Name: "ToAcct",
		Kind: apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT, Local: true, Agent: "gate",
	})

	// 2) Provider sync excludes local agent accounts and refuses takeProvider.
	held, _, err := f.app.sharedProviders(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, leaked := held[acctID]; leaked {
		t.Fatal("local agent account leaked into sharedProviders")
	}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		return f.app.takeProvider(tx, &apppb.SharedProvider{
			Provider: &apppb.Provider{Id: uri.NewID().String(), Name: "RemoteAcct", Kind: apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT, Agent: "gate", UpdatedMs: time.Now().UnixMilli()},
		})
	}); err == nil {
		t.Fatal("takeProvider accepted PROVIDER_KIND_AGENT_ACCOUNT")
	}

	// 3) Provider pools refuse local agent accounts as members and refuse binding a session on one.
	reqSet, _ := json.Marshal(map[string]any{
		"action": "set", "pool": "p1", "agent": "gate", "policy": "ordered", "members": []string{"own", acctID},
	})
	if _, err := f.app.poolControl(f.ctx, string(reqSet)); err == nil {
		t.Fatal("poolControl set accepted local agent account")
	}
	reqOwnPool, _ := json.Marshal(map[string]any{
		"action": "set", "pool": "p2", "agent": "gate", "policy": "ordered", "members": []string{"own"},
	})
	if _, err := f.app.poolControl(f.ctx, string(reqOwnPool)); err != nil {
		t.Fatalf("setting own pool failed: %v", err)
	}
	sAcct := uri.NewID().String()
	f.must("session.create", &apppb.CreateSession{Id: sAcct, Agent: "gate", Cwd: t.TempDir(), Provider: acctID})
	reqBind, _ := json.Marshal(map[string]any{
		"action": "bind", "pool": "p2", "session": sAcct, "model": "default-only-model",
	})
	if _, err := f.app.poolControl(f.ctx, string(reqBind)); err == nil {
		t.Fatal("poolControl bind accepted session on local agent account")
	}

	// 4) Bridge engineWith refuses local agent account.
	if _, err := f.app.engineWith("gate", loadProviderRow(t, f, acctID)); err == nil {
		t.Fatal("engineWith accepted local agent account")
	}

	// 5) Exit checkExitEngines rejects local agent account and exitAdapter.Stored excludes it.
	if _, err := checkExitEngines(&apppb.Engines{
		Engines: []*apppb.Engine{{
			Agent:     "gate",
			Name:      "Gate",
			Providers: []*apppb.EngineProvider{{Id: acctID, Name: "LocalA", Kind: apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT}},
		}},
	}, time.Now()); err == nil {
		t.Fatal("checkExitEngines accepted local agent account")
	}
	for _, p := range (exitAdapter{f.app}).Stored(f.ctx) {
		if p.GetId() == acctID {
			t.Fatal("exitAdapter.Stored leaked local agent account")
		}
	}
}

func TestLocalAccountSignInBusyAndDeleteBusyGuards(t *testing.T) {
	f, lg := newLocalAccountFixture(t)
	acctA := uri.NewID().String()
	acctB := uri.NewID().String()
	saveLocalAccount(t, f, acctA, "AcctA", "gate")
	saveLocalAccount(t, f, acctB, "AcctB", "gate")
	seedReadyLocalAccount(t, f, acctB, "b@example.com", "Google AI Pro", personalRestrictions(), nil)

	// Pre-create a session on acctA (signed out initially, seed ready after or test send rejection).
	sA := uri.NewID().String()
	f.must("session.create", &apppb.CreateSession{Id: sA, Agent: "gate", Cwd: t.TempDir(), Provider: acctA})

	inChallenge := make(chan struct{}, 1)
	lg.signInFn = func(sctx context.Context, providerID, expectedEmail string, challenge func(context.Context, SignInChallenge) (string, error)) (*apppb.PluginAccountSignInResult, error) {
		inChallenge <- struct{}{}
		code, err := challenge(sctx, SignInChallenge{URL: "https://accounts.google.com/o/oauth2/v2/auth?state=secret-state-xyz"})
		if err != nil {
			return &apppb.PluginAccountSignInResult{Problem: "sign-in canceled"}, nil
		}
		if code != "secret-auth-code-999" {
			return &apppb.PluginAccountSignInResult{Problem: "sign-in failed"}, nil
		}
		return &apppb.PluginAccountSignInResult{
			SignedIn:     true,
			Account:      &apppb.AgentAccount{Email: "alice@example.com", Label: "Google AI Pro"},
			Restrictions: personalRestrictions(),
			Models:       []*apppb.Model{{Id: "gemini-a", Name: "Gemini A"}},
		}, nil
	}

	// Open provider.signIn channel and pause while waiting for user code.
	ch := newFakeSignInChannel()
	signInDone := make(chan error, 1)
	go func() {
		signInDone <- f.app.providerSignIn(f.ctx, keywire.Peer{Role: keywire.RoleMember}, mustMarshal(&apppb.ProviderSignIn{Provider: acctA}), ch)
	}()
	<-inChallenge
	ev1 := ch.nextEvent(t)
	if !strings.HasPrefix(ev1.GetChallenge().GetUrl(), "https://accounts.google.com/") {
		t.Fatalf("unexpected challenge: %+v", ev1)
	}

	// While sign-in is open on acctA:
	// 1) Second provider.signIn on acctA -> busy.
	var rej *state.Rejection
	if err := f.app.providerSignIn(f.ctx, keywire.Peer{Role: keywire.RoleMember}, mustMarshal(&apppb.ProviderSignIn{Provider: acctA}), newFakeSignInChannel()); !errors.As(err, &rej) || rej.Code != "busy" {
		t.Fatalf("concurrent provider.signIn = %v, want busy", err)
	}
	// 2) session.send on acctA -> busy.
	f.reject("busy", "session.send", &apppb.SendMessage{SessionId: sA, Text: "blocked while signing in"})
	// 3) provider.delete on acctA -> busy.
	revA := loadProviderRow(t, f, acctA)
	f.reject("busy", "provider.delete", &apppb.DeleteProvider{
		Id: acctA, Expected: &apppb.ProviderRevision{UpdatedMs: revA.GetUpdatedMs(), KeyVersion: revA.GetKeyVersion()},
	})
	// 4) turnProvider directly on acctA -> refused while signing in.
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sA)
		if err != nil {
			return err
		}
		_, refused, err := f.app.turnProvider(tx, s)
		if err != nil || refused == "" {
			t.Fatalf("turnProvider during sign-in = %q, %v; want refusal", refused, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// 5) Meanwhile acctB is NOT blocked!
	sB := uri.NewID().String()
	f.must("session.create", &apppb.CreateSession{Id: sB, Agent: "gate", Cwd: t.TempDir(), Provider: acctB})
	f.send(sB, "hello-b")
	<-lg.started
	lg.release <- nil
	f.waitIdle(sB)

	// Send the authorization code and finish sign-in.
	ch.recvd <- mustMarshal(&apppb.ProviderSignInReply{Code: "secret-auth-code-999"})
	ev2 := ch.nextEvent(t)
	if !ev2.GetDone().GetSignedIn() || ev2.GetDone().GetProblem() != "" {
		t.Fatalf("sign-in done = %+v", ev2)
	}
	if err := <-signInDone; err != nil {
		t.Fatalf("providerSignIn returned %v", err)
	}

	// Verify Provider row updated with READY, email, tier, models, rotated KeyVersion, and NO URL/code leaked.
	afterA := loadProviderRow(t, f, acctA)
	if afterA.GetState() != apppb.AgentState_AGENT_STATE_READY ||
		afterA.GetAccount().GetEmail() != "alice@example.com" ||
		afterA.GetKeyVersion() == revA.GetKeyVersion() ||
		len(afterA.GetAccountModels()) != 1 {
		t.Fatalf("after sign-in row = %+v", afterA)
	}
	rawRow, _ := proto.Marshal(afterA)
	for _, secret := range []string{"secret-state-xyz", "secret-auth-code-999"} {
		if strings.Contains(string(rawRow), secret) {
			t.Fatalf("leaked %q in provider row", secret)
		}
	}

	// Re-login guard when previously signed in without a known email -> invalid.
	noEmailID := uri.NewID().String()
	saveLocalAccount(t, f, noEmailID, "NoEmail", "gate")
	seedReadyLocalAccount(t, f, noEmailID, "", "Google AI Pro", personalRestrictions(), nil)
	if err := f.app.providerSignIn(f.ctx, keywire.Peer{Role: keywire.RoleMember}, mustMarshal(&apppb.ProviderSignIn{Provider: noEmailID}), newFakeSignInChannel()); !errors.As(err, &rej) || rej.Code != "invalid" {
		t.Fatalf("re-login with empty email = %v, want invalid", err)
	}

	// Delete while a turn is running on acctA -> busy (and running turn is NOT canceled!).
	f.send(sA, "running-turn")
	<-lg.started
	f.reject("busy", "provider.delete", &apppb.DeleteProvider{
		Id: acctA, Expected: &apppb.ProviderRevision{UpdatedMs: afterA.GetUpdatedMs(), KeyVersion: afterA.GetKeyVersion()},
	})
	// Turn is still running; releasing it completes cleanly.
	lg.release <- nil
	f.waitIdle(sA)
	if got := f.session(sA).GetLastTurn().GetStatus(); got != apppb.TurnStatus_TURN_STATUS_COMPLETED {
		t.Fatalf("running turn was disturbed by rejected delete: %v", got)
	}

	// Now delete succeeds and triggers AccountDelete asynchronously.
	f.must("provider.delete", &apppb.DeleteProvider{
		Id: acctA, Expected: &apppb.ProviderRevision{UpdatedMs: afterA.GetUpdatedMs(), KeyVersion: afterA.GetKeyVersion()},
	})
	deadline := time.Now().Add(4 * time.Second)
	for {
		lg.mu.Lock()
		deleted := slices.Contains(lg.deleted, acctA)
		lg.mu.Unlock()
		if deleted {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("AccountDelete was not called after provider.delete")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestLocalAccountNeverFallsBackEitherDirection(t *testing.T) {
	f, lg := newLocalAccountFixture(t)
	acctA := uri.NewID().String()
	saveLocalAccount(t, f, acctA, "AcctA", "gate")
	seedReadyLocalAccount(t, f, acctA, "a@example.com", "Google AI Pro", personalRestrictions(), []*apppb.Model{{Id: "m-a"}})

	// 1) Added -> Default NEVER: on ErrOAuthExpired, mark acctA SIGNED_OUT,
	// delete limits/<acctA>, keep plan-login/<acctA>=expired, do NOT sign out default,
	// and next turn fails explicitly without ever touching default.
	sA := uri.NewID().String()
	f.must("session.create", &apppb.CreateSession{Id: sA, Agent: "gate", Cwd: t.TempDir(), Provider: acctA})
	used := 0.4
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		return putMessage(tx, limits, acctA, &apppb.ProviderLimits{
			Provider: acctA,
			Windows:  []*apppb.LimitWindow{{Id: "w", Label: "5h", Kind: apppb.LimitKind_LIMIT_KIND_FIVE_HOUR, UsedFraction: &used, Agent: "gate", ObservedAtMs: time.Now().UnixMilli()}},
		})
	}); err != nil {
		t.Fatal(err)
	}
	lg.mu.Lock()
	lg.turnHook = func(_ context.Context, s SessionRef, _ Prompt, _ Output) (bool, error) {
		if s.Provider != nil && s.Provider.ID == acctA {
			return true, ErrOAuthExpired
		}
		return false, nil
	}
	lg.mu.Unlock()
	f.send(sA, "trigger-expire")
	f.waitIdle(sA)

	// Verify acctA is SIGNED_OUT, limits deleted, plan-login=expired, and default agent stays READY.
	if row := loadProviderRow(t, f, acctA); row.GetState() != apppb.AgentState_AGENT_STATE_SIGNED_OUT {
		t.Fatalf("acctA state = %v, want SIGNED_OUT", row.GetState())
	}
	if f.rows(limits)[acctA] != nil {
		t.Fatal("limits/<acctA> was not deleted on ErrOAuthExpired")
	}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		if st := planLogin(tx, acctA, time.Now()); st != apppb.PlanLogin_expired {
			t.Fatalf("plan-login/<acctA> = %v, want expired", st)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if f.agentRow("gate").GetState() == apppb.AgentState_AGENT_STATE_SIGNED_OUT {
		t.Fatal("added account expiry signed out the default agent")
	}

	// Next turn on sA must be refused explicitly and NEVER fall back to default ("").
	lg.clearTurnProviders()
	f.reject("unavailable", "session.send", &apppb.SendMessage{SessionId: sA, Text: "after-expire"})
	if got := lg.recordedTurnProviders(); len(got) != 0 {
		t.Fatalf("signed-out account fell back to turns on %v", got)
	}

	// Deleting acctA: session pinned to acctA must fail and NEVER fall back to default.
	revA := loadProviderRow(t, f, acctA)
	f.must("provider.delete", &apppb.DeleteProvider{
		Id: acctA, Expected: &apppb.ProviderRevision{UpdatedMs: revA.GetUpdatedMs(), KeyVersion: revA.GetKeyVersion()},
	})
	lg.clearTurnProviders()
	f.send(sA, "after-delete")
	f.waitIdle(sA)
	if got := f.session(sA).GetLastTurn().GetStatus(); got != apppb.TurnStatus_TURN_STATUS_FAILED {
		t.Fatalf("turn on deleted account status = %v, want FAILED", got)
	}
	if got := lg.recordedTurnProviders(); len(got) != 0 {
		t.Fatalf("deleted account fell back to turns on %v", got)
	}

	// 2) Default -> Added NEVER: create ready acctB, turn default ownOff=true.
	acctB := uri.NewID().String()
	saveLocalAccount(t, f, acctB, "AcctB", "gate")
	seedReadyLocalAccount(t, f, acctB, "b@example.com", "Google AI Pro", personalRestrictions(), []*apppb.Model{{Id: "m-b"}})
	// Even if acctB is in recent providers, standInFor must NEVER return it.
	f.app.recent.note("gate", acctB, "m-b", time.Now().UnixMilli())

	sDef := uri.NewID().String()
	f.must("session.create", &apppb.CreateSession{Id: sDef, Agent: "gate", Cwd: t.TempDir()})
	f.must("agent.setOwn", &apppb.SetAgentOwn{Agent: "gate", Off: proto.Bool(true)})

	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		id, _, err := f.app.standInFor(tx, "gate")
		if err != nil || id != "" {
			t.Fatalf("standInFor returned %q (%v), want empty (never local agent account)", id, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	lg.clearTurnProviders()
	f.send(sDef, "should-not-use-acctB")
	f.waitIdle(sDef)
	if s := f.session(sDef); s.GetLastTurn().GetStatus() != apppb.TurnStatus_TURN_STATUS_FAILED || s.GetProvider() != "" {
		t.Fatalf("default session fell back to %q (status %v)", s.GetProvider(), s.GetLastTurn())
	}
	if got := lg.recordedTurnProviders(); len(got) != 0 {
		t.Fatalf("default session ran on %v when ownOff=true", got)
	}
}

func TestDerivedSessionsInheritAccountAndStartedSessionLocksAccount(t *testing.T) {
	f, lg := newLocalAccountFixture(t)
	lg.bind = true
	acctA := uri.NewID().String()
	acctB := uri.NewID().String()
	saveLocalAccount(t, f, acctA, "AcctA", "gate")
	saveLocalAccount(t, f, acctB, "AcctB", "gate")
	seedReadyLocalAccount(t, f, acctA, "a@example.com", "Google AI Pro", personalRestrictions(), []*apppb.Model{
		{Id: "m-a1", Efforts: []*apppb.Effort{{Id: "low"}, {Id: "high"}}},
		{Id: "m-a2"},
	})
	seedReadyLocalAccount(t, f, acctB, "b@example.com", "Google AI Pro", personalRestrictions(), []*apppb.Model{{Id: "m-b"}})

	// Unstarted session CAN switch accounts freely.
	unstarted := uri.NewID().String()
	f.must("session.create", &apppb.CreateSession{Id: unstarted, Agent: "gate", Cwd: t.TempDir(), Provider: acctA})
	f.must("session.update", &apppb.UpdateSession{SessionId: unstarted, Provider: proto.String(acctB), Model: proto.String(""), Effort: proto.String("")})
	f.must("session.update", &apppb.UpdateSession{SessionId: unstarted, Provider: proto.String(""), Model: proto.String(""), Effort: proto.String("")})

	// Run one turn on sA (acctA) so Native != "" and Turns == 1.
	sA := uri.NewID().String()
	f.must("session.create", &apppb.CreateSession{Id: sA, Agent: "gate", Cwd: t.TempDir(), Provider: acctA})
	f.send(sA, "hello-a")
	<-lg.started
	lg.release <- nil
	f.waitIdle(sA)

	// Started session CANNOT switch account (to default or to acctB), but CAN change model/effort on acctA.
	f.reject("invalid", "session.update", &apppb.UpdateSession{SessionId: sA, Provider: proto.String("")})
	f.reject("invalid", "session.update", &apppb.UpdateSession{SessionId: sA, Provider: proto.String(acctB)})
	f.must("session.update", &apppb.UpdateSession{SessionId: sA, Model: proto.String("m-a1"), Effort: proto.String("high")})

	// Copy & fork: inherit acctA when provider omitted, reject switching provider.
	copyID := uri.NewID().String()
	f.must("session.create", &apppb.CreateSession{Id: copyID, Copy: sA})
	if got := f.session(copyID).GetProvider(); got != acctA {
		t.Fatalf("copy provider = %q, want %q", got, acctA)
	}
	forkID := uri.NewID().String()
	f.must("session.create", &apppb.CreateSession{Id: forkID, Copy: sA, ForkAt: "u1"})
	if got := f.session(forkID).GetProvider(); got != acctA {
		t.Fatalf("fork provider = %q, want %q", got, acctA)
	}
	f.reject("invalid", "session.create", &apppb.CreateSession{Id: uri.NewID().String(), Copy: sA, Provider: acctB})

	// Copy of a default session must reject switching to acctA.
	sDef := uri.NewID().String()
	lg.bind = false
	f.must("session.create", &apppb.CreateSession{Id: sDef, Agent: "gate", Cwd: t.TempDir()})
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sDef)
		if err != nil {
			return err
		}
		s.Native = "def-native"
		return saveSession(tx, s)
	}); err != nil {
		t.Fatal(err)
	}
	f.reject("invalid", "session.create", &apppb.CreateSession{Id: uri.NewID().String(), Copy: sDef, Provider: acctA})

	// Continue past (from history): belongs to default login; must reject added account.
	pastDir := t.TempDir()
	pastKey := pastID("gate", "hist-1")
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		return putMessage(tx, history, pastKey, &apppb.PastSession{Id: pastKey, Agent: "gate", Native: "hist-1", Cwd: pastDir, Title: "Old"})
	}); err != nil {
		t.Fatal(err)
	}
	f.reject("invalid", "session.create", &apppb.CreateSession{Id: uri.NewID().String(), From: pastKey, Provider: acctA})
	f.reject("invalid", "session.create", &apppb.CreateSession{Id: uri.NewID().String(), From: pastKey, Fork: true, Provider: acctA})
	contID := uri.NewID().String()
	f.must("session.create", &apppb.CreateSession{Id: contID, From: pastKey})
	if got := f.session(contID).GetProvider(); got != "" {
		t.Fatalf("continued past session provider = %q, want empty (default)", got)
	}

	// Same-agent child session created via session.create with empty provider inherits parent's acctA.
	childID := uri.NewID().String()
	f.must("session.create", &apppb.CreateSession{
		Id:     childID,
		Agent:  "gate",
		Cwd:    t.TempDir(),
		Parent: f.app.sessionURI(sA),
		Prompt: "child-turn",
	})
	<-lg.started
	lg.release <- nil
	f.waitIdle(childID)
	if got := f.session(childID).GetProvider(); got != acctA {
		t.Fatalf("child session provider = %q, want %q", got, acctA)
	}

	// Agent-initiated session_create copy with explicit provider="own" on acctA source is rejected.
	c := starter{uri: f.app.sessionURI(sA), agent: "gate", provider: acctA, cwd: t.TempDir(), limit: apppb.PermissionRisk_PERMISSION_RISK_FULL}
	if _, err := f.app.startSession(f.ctx, c, startArgs{Prompt: "fork", From: f.app.sessionURI(sA), Provider: ownProvider}); err == nil {
		t.Fatal("startSession allowed copying acctA session with provider=own")
	}

	// Agent-initiated same-agent child session without explicit provider inherits acctA.
	in := startArgs{Prompt: "sub"}
	inherit(&in, c)
	if in.Provider != acctA {
		t.Fatalf("inherit set provider=%q, want %q", in.Provider, acctA)
	}

	// Scheduled retry on sA keeps acctA (never switches to default).
	lg.clearTurnProviders()
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sA)
		if err != nil {
			return err
		}
		_, err = f.app.submit(tx, s, &apppb.QueuedMessage{Text: "scheduled-retry", Retry: 1}, false)
		if err != nil {
			return err
		}
		return saveSession(tx, s)
	}); err != nil {
		t.Fatal(err)
	}
	<-lg.started
	lg.release <- nil
	f.waitIdle(sA)
	if got := lg.recordedTurnProviders(); !slices.Equal(got, []string{acctA}) {
		t.Fatalf("scheduled retry ran on %v, want [%s]", got, acctA)
	}
}

func TestLocalAccountModelsRestrictionsPermissionAndRefresh(t *testing.T) {
	f, lg := newLocalAccountFixture(t)
	acctA := uri.NewID().String()
	saveLocalAccount(t, f, acctA, "AcctA", "gate")

	// Empty model is allowed on a local account even before models are discovered.
	sA := uri.NewID().String()
	f.must("session.create", &apppb.CreateSession{Id: sA, Agent: "gate", Cwd: t.TempDir(), Provider: acctA})

	// Unprobed (Account==nil even if State==READY) must be refused by mayRun.
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		p, err := loadProvider(tx, acctA)
		if err != nil {
			return err
		}
		p.State = apppb.AgentState_AGENT_STATE_READY
		p.Account = nil
		if err := putMessage(tx, providers, acctA, p); err != nil {
			return err
		}
		s, err := loadSession(tx, sA)
		if err != nil {
			return err
		}
		if err := f.app.mayRun(tx, s, apppb.AgentUse_AGENT_USE_PERSON); err == nil {
			t.Fatal("mayRun allowed unprobed local account (Account==nil)")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Personal restrictions allow PERSON/AGENT/SCHEDULED and refuse GUEST; Enterprise (Restrictions==nil) allows GUEST.
	seedReadyLocalAccount(t, f, acctA, "a@example.com", "Google AI Pro", personalRestrictions(), []*apppb.Model{{Id: "acct-only-model"}})
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sA)
		if err != nil {
			return err
		}
		if err := f.app.mayRun(tx, s, apppb.AgentUse_AGENT_USE_PERSON); err != nil {
			t.Fatalf("personal account refused PERSON: %v", err)
		}
		if err := f.app.mayRun(tx, s, apppb.AgentUse_AGENT_USE_GUEST); err == nil {
			t.Fatal("personal account allowed GUEST")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	seedReadyLocalAccount(t, f, acctA, "a@example.com", "Gemini Enterprise", nil, []*apppb.Model{{Id: "acct-only-model"}})
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sA)
		if err != nil {
			return err
		}
		if err := f.app.mayRun(tx, s, apppb.AgentUse_AGENT_USE_GUEST); err != nil {
			t.Fatalf("enterprise account refused GUEST: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// providerModels & checkTurnChoice do NOT borrow default's catalog ("default-only-model").
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		p, err := loadProvider(tx, acctA)
		if err != nil {
			return err
		}
		list, _, err := f.app.providerModels(tx, "gate", p, "")
		if err != nil || len(list) != 1 || list[0].GetId() != "acct-only-model" {
			t.Fatalf("providerModels = %+v, %v", list, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	checkTurn := &turn{agent: lg, ref: SessionRef{ID: sA, Model: "default-only-model", Provider: &Provider{ID: acctA, Kind: apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT}}}
	if err := f.app.checkTurnChoice(f.ctx, sA, checkTurn); !errors.Is(err, ErrModelUnavailable) {
		t.Fatalf("checkTurnChoice borrowed default model: %v, want ErrModelUnavailable", err)
	}

	// A placeholder from a passive probe does not revoke a saved choice.
	seedReadyLocalAccount(t, f, acctA, "a@example.com", "Gemini Enterprise", nil, []*apppb.Model{{Name: "Default"}})
	checkTurn.ref.Model = "acct-only-model"
	if err := f.app.checkTurnChoice(f.ctx, sA, checkTurn); err != nil || checkTurn.ref.Provider.ID != acctA {
		t.Fatalf("cold local account rejected or rerouted: %v", err)
	}
	seedReadyLocalAccount(t, f, acctA, "a@example.com", "Gemini Enterprise", nil, []*apppb.Model{{Id: "acct-only-model"}})

	// Output.Account on acctA updates providers/<acctA> and NEVER overwrites agents/gate.
	// Also test SetPermission mid-turn carries s.Provider.ID == acctA.
	lg.mu.Lock()
	lg.turnHook = func(ctx context.Context, s SessionRef, p Prompt, out Output) (bool, error) {
		if s.Provider != nil && s.Provider.ID == acctA {
			if err := out.Account(&apppb.AgentAccount{Label: "Google AI Ultra"}, personalRestrictions()); err != nil {
				return true, err
			}
		}
		return false, nil
	}
	lg.mu.Unlock()
	f.send(sA, "check-account-and-perm")
	<-lg.started
	f.must("session.update", &apppb.UpdateSession{
		SessionId:          sA,
		Permission:         proto.String("full"),
		PermissionRevision: proto.Int64(f.session(sA).GetPermissionRevision()),
	})
	f.eventually("SetPermission called", func() bool {
		lg.mu.Lock()
		defer lg.mu.Unlock()
		return len(lg.permProviders) > 0
	})
	lg.release <- nil
	f.waitIdle(sA)

	lg.mu.Lock()
	gotPerms := slices.Clone(lg.permProviders)
	lg.mu.Unlock()
	if !slices.Equal(gotPerms, []string{acctA}) {
		t.Fatalf("SetPermission received providers %v, want [%s]", gotPerms, acctA)
	}
	if row := loadProviderRow(t, f, acctA); row.GetAccount().GetLabel() != "Google AI Ultra" || row.GetAccount().GetEmail() != "a@example.com" {
		t.Fatalf("Output.Account did not update provider row cleanly: %+v", row.GetAccount())
	}
	if def := f.agentRow("gate"); def.GetAccount().GetLabel() == "Google AI Ultra" {
		t.Fatal("Output.Account on added account overwrote default agent row")
	}

	// queueLocalAccountProbe (used by agent.refresh) discovers and updates the account.
	probedCh := make(chan bool, 1)
	lg.mu.Lock()
	lg.modelReadHook = func(context.Context) ([]*apppb.Model, error) { return []*apppb.Model{{Id: "refreshed-model"}}, nil }
	lg.probeFn = func(_ context.Context, providerID string, discover bool) (*apppb.PluginAccountProbeResult, error) {
		if providerID == acctA {
			select {
			case probedCh <- discover:
			default:
			}
		}
		return &apppb.PluginAccountProbeResult{
			Account:      &apppb.AgentAccount{Email: "a@example.com", Label: "Refreshed Tier"},
			Restrictions: personalRestrictions(),
			Models:       []*apppb.Model{{Id: "refreshed-model"}},
		}, nil
	}
	lg.mu.Unlock()
	f.app.queueLocalAccountProbe("gate")
	select {
	case discover := <-probedCh:
		if !discover {
			t.Fatal("refresh probe did not set discover=true")
		}
	case <-time.After(4 * time.Second):
		t.Fatal("queueLocalAccountProbe did not run")
	}
	f.eventually("refreshed account and models", func() bool {
		row := loadProviderRow(t, f, acctA)
		return row.GetAccount().GetLabel() == "Refreshed Tier" && len(row.GetAccountModels()) == 1 && row.GetAccountModels()[0].GetId() == "refreshed-model"
	})
}

func TestPerAccountLimitsConcurrentAndStaleWriteDropped(t *testing.T) {
	f, lg := newLocalAccountFixture(t)
	acctA := uri.NewID().String()
	acctOut := uri.NewID().String()
	saveLocalAccount(t, f, acctA, "AcctA", "gate")
	saveLocalAccount(t, f, acctOut, "SignedOutAcct", "gate")
	seedReadyLocalAccount(t, f, acctA, "a@example.com", "Google AI Pro", personalRestrictions(), nil)

	// 1) Concurrent plan reads: default "home:gate" and acctA must NOT cancel each other!
	defEntered := make(chan struct{}, 1)
	acctEntered := make(chan struct{}, 1)
	releaseBoth := make(chan struct{})

	lg.mu.Lock()
	lg.defaultPlanFn = func(ctx context.Context, _ bool) ([]*apppb.LimitWindow, error) {
		select {
		case defEntered <- struct{}{}:
		default:
		}
		select {
		case <-releaseBoth:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		used := 0.15
		return []*apppb.LimitWindow{{Id: "w-def", Label: "5h", Kind: apppb.LimitKind_LIMIT_KIND_FIVE_HOUR, UsedFraction: &used}}, nil
	}
	lg.accountPlanFn = func(ctx context.Context, p *Provider, _ bool) ([]*apppb.LimitWindow, error) {
		if p != nil && p.ID == acctA {
			select {
			case acctEntered <- struct{}{}:
			default:
			}
			select {
			case <-releaseBoth:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			used := 0.65
			return []*apppb.LimitWindow{{Id: "w-a", Label: "5h", Kind: apppb.LimitKind_LIMIT_KIND_FIVE_HOUR, UsedFraction: &used}}, nil
		}
		return nil, nil
	}
	lg.mu.Unlock()

	if _, err := (limitsReader{f.app}).Query(f.ctx, keywire.Peer{Role: keywire.RoleMember}, nil); err != nil {
		t.Fatal(err)
	}
	// Both must be in-flight simultaneously (proving planReads is keyed by planID, not agent).
	select {
	case <-defEntered:
	case <-time.After(4 * time.Second):
		t.Fatal("default plan read did not start")
	}
	select {
	case <-acctEntered:
	case <-time.After(4 * time.Second):
		t.Fatal("account plan read did not start concurrently with default")
	}
	close(releaseBoth)

	// Wait until both limits rows appear and verify limits.list returns both and omits signed-out acctOut.
	deadline := time.Now().Add(4 * time.Second)
	for {
		rows := f.rows(limits)
		if rows["home:gate"] != nil && rows[acctA] != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("limits not stored for both accounts: keys=%v", rows)
		}
		time.Sleep(10 * time.Millisecond)
	}
	listedBytes, err := (limitsLister{f.app}).Query(f.ctx, keywire.Peer{Role: keywire.RoleMember}, nil)
	if err != nil {
		t.Fatal(err)
	}
	listed := &apppb.ListedLimits{}
	if err := proto.Unmarshal(listedBytes, listed); err != nil {
		t.Fatal(err)
	}
	gotPlans := map[string]float64{}
	for _, p := range listed.GetProviders() {
		if len(p.GetWindows()) > 0 {
			gotPlans[p.GetId()] = p.GetWindows()[0].GetUsedFraction()
		} else {
			gotPlans[p.GetId()] = -1
		}
	}
	if math.Abs(gotPlans["home:gate"]-0.15) > 1e-6 || math.Abs(gotPlans[acctA]-0.65) > 1e-6 {
		t.Fatalf("limits.list = %v", gotPlans)
	}
	if _, hasOut := gotPlans[acctOut]; hasOut {
		t.Fatal("signed-out local account appeared in limits.list")
	}

	// 2) Stale late writeback dropped: start a read on acctA with version V1,
	// expire acctA (rotating version to V2 + deleting limits/<acctA> + writing plan-login=expired)
	// while the V1 read is in-flight, then let V1 return windows -> MUST NOT write back!
	staleEntered := make(chan struct{}, 1)
	releaseStale := make(chan struct{})
	lg.mu.Lock()
	lg.accountPlanFn = func(_ context.Context, p *Provider, _ bool) ([]*apppb.LimitWindow, error) {
		if p != nil && p.ID == acctA {
			staleEntered <- struct{}{}
			<-releaseStale
			used := 0.99
			return []*apppb.LimitWindow{{Id: "w-stale", Label: "5h", Kind: apppb.LimitKind_LIMIT_KIND_FIVE_HOUR, UsedFraction: &used}}, nil
		}
		return nil, nil
	}
	lg.mu.Unlock()

	v1 := loadProviderRow(t, f, acctA).GetKeyVersion()
	staleDone := make(chan struct{})
	go func() {
		defer close(staleDone)
		// Call readAccountPlan directly with a non-canceled ctx so it finishes
		// returning stale V1 windows and exercises currentPlanID's version guard!
		f.app.readAccountPlan(f.ctx, "gate", acctA, v1, false)
	}()
	<-staleEntered

	// Expire acctA while V1 read is in flight.
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		_, err := f.app.markLocalAccountExpired(tx, "gate", acctA, v1)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	close(releaseStale)
	<-staleDone

	if f.rows(limits)[acctA] != nil {
		t.Fatal("stale late plan read repopulated limits/<acctA> after expiration")
	}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		if st := planLogin(tx, acctA, time.Now()); st != apppb.PlanLogin_expired {
			t.Fatalf("plan-login/<acctA> = %v, want expired", st)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestAccountDeleteCrashSafeCleanupOnStartup(t *testing.T) {
	f, lg := newLocalAccountFixture(t)
	orphanID := uri.NewID().String()
	// Simulate a crash right after deleteProvider wrote the sharePrivate cleanup marker.
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		return queueAccountCleanup(tx, "gate", orphanID)
	}); err != nil {
		t.Fatal(err)
	}
	f.stop()
	f.restart()
	deadline := time.Now().Add(4 * time.Second)
	for {
		lg.mu.Lock()
		deleted := slices.Contains(lg.deleted, orphanID)
		lg.mu.Unlock()
		if deleted && f.rows(sharePrivate)[accountCleanupPrefix+"gate/"+orphanID] == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("startup crash-safe cleanup did not finish (deleted=%v, key=%v)", deleted, f.rows(sharePrivate)[accountCleanupPrefix+"gate/"+orphanID])
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRestartTurnWithEmptyEmailPreservesStoredEmailForRelogin(t *testing.T) {
	f, lg := newLocalAccountFixture(t)
	acctID := uri.NewID().String()
	saveLocalAccount(t, f, acctID, "Alice", "gate")
	seedReadyLocalAccount(t, f, acctID, "alice@example.com", "Google AI Pro", personalRestrictions(), nil)

	// Keep account ready on startup probe (empty email simulates probe/turn without email).
	lg.mu.Lock()
	lg.probeFn = func(_ context.Context, providerID string, _ bool) (*apppb.PluginAccountProbeResult, error) {
		return &apppb.PluginAccountProbeResult{
			Account:      &apppb.AgentAccount{Label: "Google AI Pro", Email: ""},
			Restrictions: personalRestrictions(),
		}, nil
	}
	lg.turnHook = func(_ context.Context, s SessionRef, _ Prompt, out Output) (bool, error) {
		if s.Provider != nil && s.Provider.ID == acctID {
			if err := out.Account(&apppb.AgentAccount{Label: "Google AI Ultra", Email: ""}, personalRestrictions()); err != nil {
				return true, err
			}
		}
		return false, nil
	}
	lg.mu.Unlock()

	sID := uri.NewID().String()
	f.must("session.create", &apppb.CreateSession{Id: sID, Agent: "gate", Cwd: t.TempDir(), Provider: acctID})

	// Restart Node, wait for startup, then run a turn whose Output.Account omits email.
	f.stop()
	f.restart()
	f.eventually("restart ready", func() bool {
		f.app.mu.Lock()
		ready := f.app.runCtx != nil
		f.app.mu.Unlock()
		return ready && f.agentRow("gate") != nil
	})
	f.send(sID, "after-restart")
	<-lg.started
	lg.release <- nil
	f.waitIdle(sID)

	row := loadProviderRow(t, f, acctID)
	if row.GetAccount().GetEmail() != "alice@example.com" || row.GetAccount().GetLabel() != "Google AI Ultra" {
		t.Fatalf("empty email overwrote stored email: %+v", row.GetAccount())
	}

	// Re-login after restart + turn must still receive expectedEmail="alice@example.com" and succeed.
	var gotExpected string
	lg.mu.Lock()
	lg.signInFn = func(sctx context.Context, providerID, expectedEmail string, challenge func(context.Context, SignInChallenge) (string, error)) (*apppb.PluginAccountSignInResult, error) {
		gotExpected = expectedEmail
		code, err := challenge(sctx, SignInChallenge{URL: "https://accounts.google.com/o/oauth2/v2/auth?relogin=1"})
		if err != nil || code != "relogin-code" {
			return &apppb.PluginAccountSignInResult{Problem: "sign-in failed"}, nil
		}
		return &apppb.PluginAccountSignInResult{
			SignedIn:     true,
			Account:      &apppb.AgentAccount{Email: "alice@example.com", Label: "Google AI Ultra"},
			Restrictions: personalRestrictions(),
		}, nil
	}
	lg.mu.Unlock()

	ch := newFakeSignInChannel()
	done := make(chan error, 1)
	go func() {
		done <- f.app.providerSignIn(f.ctx, keywire.Peer{Role: keywire.RoleMember}, mustMarshal(&apppb.ProviderSignIn{Provider: acctID}), ch)
	}()
	_ = ch.nextEvent(t)
	ch.recvd <- mustMarshal(&apppb.ProviderSignInReply{Code: "relogin-code"})
	ev := ch.nextEvent(t)
	if err := <-done; err != nil || !ev.GetDone().GetSignedIn() {
		t.Fatalf("re-login after restart+turn failed: ev=%+v err=%v", ev, err)
	}
	if gotExpected != "alice@example.com" {
		t.Fatalf("expectedEmail = %q, want alice@example.com", gotExpected)
	}
}

func TestTurnStartWindowBlocksDeleteAndSignIn(t *testing.T) {
	f, lg := newLocalAccountFixture(t)
	acctA := uri.NewID().String()
	saveLocalAccount(t, f, acctA, "AcctA", "gate")
	seedReadyLocalAccount(t, f, acctA, "a@example.com", "Google AI Pro", personalRestrictions(), []*apppb.Model{{Id: "m-a"}})

	sA := uri.NewID().String()
	f.must("session.create", &apppb.CreateSession{Id: sA, Agent: "gate", Cwd: t.TempDir(), Provider: acctA, Model: "m-a"})

	entered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	f.app.onBeforeActiveTurn = func(sessionID string) {
		if sessionID == sA {
			close(entered)
			<-release
		}
	}
	t.Cleanup(func() { f.app.onBeforeActiveTurn = nil })

	// Queue a turn and pause right between state commit and a.active[id] = start.
	f.send(sA, "in-start-window")
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for turn start window")
	}

	// Both delete and sign-in MUST be rejected with busy during this window.
	rev := loadProviderRow(t, f, acctA)
	f.reject("busy", "provider.delete", &apppb.DeleteProvider{
		Id:       acctA,
		Expected: &apppb.ProviderRevision{UpdatedMs: rev.GetUpdatedMs(), KeyVersion: rev.GetKeyVersion()},
	})

	ch := newFakeSignInChannel()
	err := f.app.providerSignIn(f.ctx, keywire.Peer{Role: keywire.RoleMember}, mustMarshal(&apppb.ProviderSignIn{Provider: acctA}), ch)
	if rej, ok := errors.AsType[*state.Rejection](err); !ok || rej.Code != "busy" {
		t.Fatalf("provider.signIn during turn start window = %v, want busy", err)
	}

	unblock()
	<-lg.started
	lg.release <- nil
	f.waitIdle(sA)

	// After the turn completes, delete succeeds cleanly and no accountOps entry leaks.
	rev = loadProviderRow(t, f, acctA)
	f.must("provider.delete", &apppb.DeleteProvider{
		Id:       acctA,
		Expected: &apppb.ProviderRevision{UpdatedMs: rev.GetUpdatedMs(), KeyVersion: rev.GetKeyVersion()},
	})
	f.app.mu.Lock()
	leaked := len(f.app.accountOps)
	f.app.mu.Unlock()
	if leaked != 0 {
		t.Fatalf("accountOps leaked %d entries", leaked)
	}
}

func TestAccountCleanupSkipsExistingProviderRow(t *testing.T) {
	f, lg := newLocalAccountFixture(t)
	acctA := uri.NewID().String()
	saveLocalAccount(t, f, acctA, "AcctA", "gate")

	// Plant a stale cleanup marker while providers/<acctA> still exists.
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		return queueAccountCleanup(tx, "gate", acctA)
	}); err != nil {
		t.Fatal(err)
	}
	f.app.runAccountCleanups(f.ctx)

	lg.mu.Lock()
	deleted := append([]string(nil), lg.deleted...)
	lg.mu.Unlock()
	if len(deleted) != 0 {
		t.Fatalf("cleanup deleted directory for existing provider: %v", deleted)
	}
	// Stale marker should have been pruned so it does not loop forever.
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		if _, ok, err := tx.Get(sharePrivate, accountCleanupPrefix+"gate/"+acctA); err != nil || ok {
			t.Fatalf("stale cleanup marker still present: ok=%v err=%v", ok, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestProviderSignInRejectsGuestTokenAndTemporaryDevice(t *testing.T) {
	devices := newFakeDevices()
	a := &App{Devices: devices}
	kept := peerOf(1, keywire.RoleMember)
	temp := peerOf(2, keywire.RoleMember)
	guest := keywire.Peer{Role: keywire.RoleGuest, Key: keywire.Key{3}, Guest: &keywire.GuestPeer{}}
	tok := &apppb.Token{Id: uri.NewID().String(), Level: apppb.TokenLevel_TOKEN_LEVEL_CONTROL}
	tokenPeer := keywire.Peer{Key: tokenPeerKey(tok.GetId())}
	devices.stand(kept.Key.String(), "member")
	devices.stand(temp.Key.String(), "temporary")

	if err := a.Authorize(t.Context(), state.AuthRequest{Peer: kept, Kind: state.KindOpenChannel, Name: "provider.signIn"}); err != nil {
		t.Fatalf("permanent device rejected: %v", err)
	}
	for name, tc := range map[string]struct {
		ctx  context.Context
		peer keywire.Peer
	}{
		"guest":     {ctx: t.Context(), peer: guest},
		"temporary": {ctx: t.Context(), peer: temp},
		"token":     {ctx: withToken(t.Context(), tok), peer: tokenPeer},
	} {
		if err := a.Authorize(tc.ctx, state.AuthRequest{Peer: tc.peer, Kind: state.KindOpenChannel, Name: "provider.signIn"}); err == nil {
			t.Fatalf("provider.signIn admitted %s caller, want forbidden", name)
		}
	}
}

func TestChildSessionExplicitOwnDoesNotInheritParentAccount(t *testing.T) {
	f, _ := newLocalAccountFixture(t)
	acctA := uri.NewID().String()
	saveLocalAccount(t, f, acctA, "AcctA", "gate")
	seedReadyLocalAccount(t, f, acctA, "a@example.com", "Google AI Pro", personalRestrictions(), []*apppb.Model{{Id: "m-a"}})

	sParent := uri.NewID().String()
	f.must("session.create", &apppb.CreateSession{Id: sParent, Agent: "gate", Cwd: t.TempDir(), Provider: acctA, Model: "m-a"})

	c := starter{
		uri:      f.app.sessionURI(sParent),
		agent:    "gate",
		provider: acctA,
		model:    "m-a",
		cwd:      t.TempDir(),
		limit:    apppb.PermissionRisk_PERMISSION_RISK_FULL,
	}

	// Explicit provider: "own" must stay on default ("") rather than inheriting acctA.
	childOwn, err := f.app.startSession(f.ctx, c, startArgs{
		Prompt:   "run on default",
		Agent:    "gate",
		Provider: ownProvider,
	})
	if err != nil {
		t.Fatalf("startSession explicit own failed: %v", err)
	}
	if got := f.session(childOwn).GetProvider(); got != "" {
		t.Fatalf("explicit own child session got provider %q, want empty (default)", got)
	}

	// Omitting provider still inherits acctA from parent.
	childInherit, err := f.app.startSession(f.ctx, c, startArgs{
		Prompt: "inherit parent",
		Agent:  "gate",
	})
	if err != nil {
		t.Fatalf("startSession inherit failed: %v", err)
	}
	if got := f.session(childInherit).GetProvider(); got != acctA {
		t.Fatalf("inherited child session got provider %q, want %q", got, acctA)
	}
}

type localAccountWakes struct {
	*localAccountGate
	wmu   sync.Mutex
	awake bool
}

func (w *localAccountWakes) Woken(func(string)) {}

func (w *localAccountWakes) Awake(SessionRef) bool {
	w.wmu.Lock()
	defer w.wmu.Unlock()
	return w.awake
}

func (w *localAccountWakes) FollowWoken(ctx context.Context, _ SessionRef, _ Output) error {
	w.wmu.Lock()
	w.awake = false
	w.wmu.Unlock()
	select {
	case w.started <- "woken":
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-w.release:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestWokenTurnBlockedByAccountOpDoesNotCommitRunningState(t *testing.T) {
	var w *localAccountWakes
	f := newFixtureWith(t, func(g *gate) Agent {
		w = &localAccountWakes{
			localAccountGate: newLocalAccountGate(g),
		}
		return w
	}, func(a *App) {
		a.Secrets = filepath.Join(t.TempDir(), "secrets")
	})
	f.eventually("app startup", func() bool {
		f.app.mu.Lock()
		ready := f.app.runCtx != nil
		f.app.mu.Unlock()
		return ready && f.agentRow("gate") != nil
	})
	acctA := uri.NewID().String()
	saveLocalAccount(t, f, acctA, "AcctA", "gate")
	seedReadyLocalAccount(t, f, acctA, "a@example.com", "Google AI Pro", personalRestrictions(), []*apppb.Model{{Id: "m-a"}})

	sid := uri.NewID().String()
	f.must("session.create", &apppb.CreateSession{
		Id:       sid,
		Agent:    "gate",
		Cwd:      t.TempDir(),
		Provider: acctA,
		Model:    "m-a",
	})
	if s := f.session(sid); s.GetState() != apppb.SessionState_SESSION_STATE_IDLE || s.GetTurns() != 0 {
		t.Fatalf("initial session state=%v turns=%d", s.GetState(), s.GetTurns())
	}

	// Occupy the account with an in-progress sign-in so woken turn cannot claim it.
	if err := f.app.beginAccountSignIn(acctA); err != nil {
		t.Fatalf("beginAccountSignIn: %v", err)
	}
	defer f.app.endAccountSignIn(acctA)

	w.wmu.Lock()
	w.awake = true
	w.wmu.Unlock()

	if err := f.app.step(f.ctx, sid); err != nil {
		t.Fatalf("step: %v", err)
	}
	s := f.session(sid)
	if s.GetState() != apppb.SessionState_SESSION_STATE_IDLE || s.GetTurns() != 0 {
		t.Fatalf("blocked woken turn committed running state: state=%v turns=%d", s.GetState(), s.GetTurns())
	}
}

func newLocalAccountWokenFixture(t *testing.T) (*fixture, *localAccountWakes, string, string) {
	t.Helper()
	var w *localAccountWakes
	f := newFixtureWith(t, func(g *gate) Agent {
		w = &localAccountWakes{
			localAccountGate: newLocalAccountGate(g),
		}
		return w
	}, func(a *App) {
		a.Secrets = filepath.Join(t.TempDir(), "secrets")
	})
	f.eventually("app startup", func() bool {
		f.app.mu.Lock()
		ready := f.app.runCtx != nil
		f.app.mu.Unlock()
		return ready && f.agentRow("gate") != nil
	})
	acctA := uri.NewID().String()
	saveLocalAccount(t, f, acctA, "AcctA", "gate")
	seedReadyLocalAccount(t, f, acctA, "a@example.com", "Google AI Pro", personalRestrictions(), []*apppb.Model{{Id: "m-a"}})

	sid := uri.NewID().String()
	f.must("session.create", &apppb.CreateSession{
		Id:       sid,
		Agent:    "gate",
		Cwd:      t.TempDir(),
		Provider: acctA,
		Model:    "m-a",
	})
	return f, w, acctA, sid
}

func TestWokenTurnBlockedBySignInRetriesWhenReleased(t *testing.T) {
	f, w, acctA, sid := newLocalAccountWokenFixture(t)

	if err := f.app.beginAccountSignIn(acctA); err != nil {
		t.Fatalf("beginAccountSignIn: %v", err)
	}
	released := false
	defer func() {
		if !released {
			f.app.endAccountSignIn(acctA)
		}
	}()

	w.wmu.Lock()
	w.awake = true
	w.wmu.Unlock()

	if err := f.app.step(f.ctx, sid); err != nil {
		t.Fatalf("step while signing in: %v", err)
	}
	if s := f.session(sid); s.GetState() != apppb.SessionState_SESSION_STATE_IDLE || s.GetTurns() != 0 {
		t.Fatalf("blocked woken turn committed running state: state=%v turns=%d", s.GetState(), s.GetTurns())
	}

	released = true
	f.app.endAccountSignIn(acctA)

	select {
	case <-w.started:
	case <-time.After(2 * time.Second):
		t.Fatal("woken session did not retry after sign-in released")
	}
	f.app.mu.Lock()
	_, inActive := f.app.active[sid]
	f.app.mu.Unlock()
	if !inActive {
		t.Fatal("woken session did not enter a.active after sign-in released")
	}
	w.release <- nil
	f.waitIdle(sid)
	if s := f.session(sid); s.GetTurns() != 1 {
		t.Fatalf("turns = %d, want 1", s.GetTurns())
	}
	f.app.mu.Lock()
	left := len(f.app.accountOps)
	f.app.mu.Unlock()
	if left != 0 {
		t.Fatalf("accountOps not pruned: len=%d", left)
	}
}

func TestWokenTurnBlockedByDeleteRetriesWhenReleased(t *testing.T) {
	f, w, acctA, sid := newLocalAccountWokenFixture(t)

	if err := f.app.beginAccountDelete(acctA); err != nil {
		t.Fatalf("beginAccountDelete: %v", err)
	}
	released := false
	defer func() {
		if !released {
			f.app.endAccountDelete(acctA)
		}
	}()

	w.wmu.Lock()
	w.awake = true
	w.wmu.Unlock()

	if err := f.app.step(f.ctx, sid); err != nil {
		t.Fatalf("step while deleting: %v", err)
	}
	if s := f.session(sid); s.GetState() != apppb.SessionState_SESSION_STATE_IDLE || s.GetTurns() != 0 {
		t.Fatalf("blocked woken turn committed running state: state=%v turns=%d", s.GetState(), s.GetTurns())
	}

	released = true
	f.app.endAccountDelete(acctA)

	select {
	case <-w.started:
	case <-time.After(2 * time.Second):
		t.Fatal("woken session did not retry after delete released")
	}
	f.app.mu.Lock()
	_, inActive := f.app.active[sid]
	f.app.mu.Unlock()
	if !inActive {
		t.Fatal("woken session did not enter a.active after delete released")
	}
	w.release <- nil
	f.waitIdle(sid)
	if s := f.session(sid); s.GetTurns() != 1 {
		t.Fatalf("turns = %d, want 1", s.GetTurns())
	}
	f.app.mu.Lock()
	left := len(f.app.accountOps)
	f.app.mu.Unlock()
	if left != 0 {
		t.Fatalf("accountOps not pruned: len=%d", left)
	}
}

func TestWokenNilStartingAccountLeavesNoStartingCount(t *testing.T) {
	f, w, acctA, sid := newLocalAccountWokenFixture(t)

	w.wmu.Lock()
	w.awake = true
	w.wmu.Unlock()

	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sid)
		if err != nil {
			return err
		}
		var procs *processAsk
		got, err := f.app.woken(tx, s, f.app.agent("gate"), &procs, nil)
		if err != nil {
			return err
		}
		if got != nil {
			t.Fatalf("woken with nil startingAccount returned non-nil turn")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	f.app.mu.Lock()
	st := f.app.accountOps[acctA]
	starting := 0
	if st != nil {
		starting = st.starting
	}
	left := len(f.app.accountOps)
	f.app.mu.Unlock()
	if starting != 0 || left != 0 {
		t.Fatalf("woken with nil startingAccount leaked accountOps: starting=%d len=%d", starting, left)
	}
	if s := f.session(sid); s.GetState() != apppb.SessionState_SESSION_STATE_IDLE || s.GetTurns() != 0 {
		t.Fatalf("woken with nil startingAccount mutated session: state=%v turns=%d", s.GetState(), s.GetTurns())
	}
}

func TestProviderSignInVerificationChannel(t *testing.T) {
	const required = "account verification required"
	const link = "https://accounts.google.com/v3/signin/continue?state=synthetic"
	const callback = "http://localhost/callback?code=sample%2Freply&scope=test"
	f, lg := newLocalAccountFixture(t)
	id := uri.NewID().String()
	saveLocalAccount(t, f, id, "Account", "gate")
	before := loadProviderRow(t, f, id)
	for _, tc := range []struct {
		name, problem, url, wantProblem, wantURL string
	}{
		{"verification", required, link, required, link},
		{"ordinary parameters", required, link + "&next=100%25&response_type=code", required, link + "&next=100%25&response_type=code"},
		{"encoded key", required, link + "&c%6Fde=other", required, ""},
		{"client secret", required, link + "&clientSecret=test", required, ""},
		{"API key", required, link + "#apiKey=test", required, ""},
		{"password", required, link + "&pass-word=test", required, ""},
		{"abbreviated password", required, link + "&PassWd=test", required, ""},
		{"mixed separators", required, link + "&code%2D_verifier=test", required, ""},
		{"fragment", required, link + "#access_token=other", required, ""},
		{"fragment with state", required, link + "#state=ok&ID_TOKEN=test", required, ""},
		{"nested callback", required, link + "&next=%3Frefresh_token%3Dtest", required, ""},
		{"callback code", required, link + "&next=sample%2Freply", required, ""},
		{"spoofed host", required, "https://accounts.google.com.example.org/", required, ""},
		{"user info", required, "https://user@accounts.google.com/", required, ""},
		{"explicit port", required, "https://accounts.google.com:443/", required, ""},
		{"insecure", required, "http://accounts.google.com/", required, ""},
		{"terminal control", required, link + "\x1b", required, ""},
		{"oversized", required, link + strings.Repeat("x", maxSignInURL), required, ""},
		{"untrusted problem", "code=synthetic " + link, link, "sign-in failed", ""},
		{"code error", "authorization code is invalid or expired", link, "authorization code is invalid or expired", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lg.mu.Lock()
			lg.signInFn = func(ctx context.Context, _, _ string, challenge func(context.Context, SignInChallenge) (string, error)) (*apppb.PluginAccountSignInResult, error) {
				if _, err := challenge(ctx, SignInChallenge{URL: "https://accounts.google.com/auth"}); err != nil {
					return nil, err
				}
				return &apppb.PluginAccountSignInResult{Problem: tc.problem, VerificationUrl: tc.url}, nil
			}
			lg.mu.Unlock()
			ch := newFakeSignInChannel()
			ch.recvd <- mustMarshal(&apppb.ProviderSignInReply{Code: callback})
			if err := f.app.providerSignIn(f.ctx, keywire.Peer{Role: keywire.RoleMember}, mustMarshal(&apppb.ProviderSignIn{Provider: id}), ch); err != nil {
				t.Fatal(err)
			}
			if ch.nextEvent(t).GetChallenge() == nil {
				t.Fatal("missing challenge")
			}
			done := ch.nextEvent(t).GetDone()
			if done.GetSignedIn() || done.GetProblem() != tc.wantProblem || done.GetVerificationUrl() != tc.wantURL {
				t.Fatal("unexpected failure details on sign-in channel")
			}
			if !proto.Equal(before, loadProviderRow(t, f, id)) {
				t.Fatal("failed sign-in changed the provider")
			}
		})
	}
}

func (a *localAccountGate) DiscoverModels(context.Context) error { return nil }

func (a *localAccountGate) AccountModels(ctx context.Context, id string) ([]*apppb.Model, error) {
	a.mu.Lock()
	a.modelReads = append(a.modelReads, id)
	hook := a.modelReadHook
	a.mu.Unlock()
	if hook != nil {
		return hook(ctx)
	}
	return []*apppb.Model{{Id: id}}, nil
}

func TestEffortResetKeepsListedModel(t *testing.T) {
	for _, provider := range []string{"", uri.NewID().String()} {
		for _, cold := range [][]*apppb.Model{nil, {{Name: "Default"}}} {
			t.Run("account="+provider, func(t *testing.T) {
				f, lg := newLocalAccountFixture(t, func(_ *App, g *localAccountGate) {
					if provider != "" {
						g.probeFn = readyLocalAccountProbe("a@example.com", "Extra")
					}
				})
				waitModels(t, f)
				if provider != "" {
					saveLocalAccount(t, f, provider, "Extra", "gate")
				}
				set := func(list []*apppb.Model) {
					if provider != "" {
						seedReadyLocalAccount(t, f, provider, "a@example.com", "Extra", nil, list)
						return
					}
					setDefaultModels(t, f, lg, list)
				}
				set([]*apppb.Model{{Id: "big", Efforts: []*apppb.Effort{{Id: "low"}}}})
				f.must("session.create", &apppb.CreateSession{Id: sid, Agent: "gate", Provider: provider, Cwd: t.TempDir(), Model: "big", Effort: "low"})
				set(cold)
				f.must("session.update", &apppb.UpdateSession{SessionId: sid, Effort: proto.String("")})
				s := f.session(sid)
				if !s.ResetEffort || s.CustomModel || s.Model != "big" || s.Provider != provider || s.Effort != "" {
					t.Errorf("effort reset changed the choice: %v", s)
				}
				set([]*apppb.Model{{Id: "other"}})
				tr := &turn{agent: lg, ref: SessionRef{ID: sid, Model: s.Model, CustomModel: s.CustomModel}}
				if provider != "" {
					tr.ref.Provider = &Provider{ID: provider, Kind: apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT}
				}
				if err := f.app.checkTurnChoice(f.ctx, sid, tr); !errors.Is(err, ErrModelUnavailable) {
					t.Fatalf("removed model after reset: %v", err)
				}
			})
		}
	}
}

func TestTurnReadsOnlyItsLocalAccountModels(t *testing.T) {
	f, lg := newLocalAccountFixture(t)
	id := uri.NewID().String()
	saveLocalAccount(t, f, id, "Extra", "gate")
	seedReadyLocalAccount(t, f, id, "a@example.com", "Extra", nil, []*apppb.Model{{Name: "Default"}})
	f.must("session.create", &apppb.CreateSession{Id: sid, Agent: "gate", Provider: id, Cwd: t.TempDir()})
	lg.mu.Lock()
	lg.modelReadHook = func(context.Context) ([]*apppb.Model, error) { return []*apppb.Model{{Id: "old"}}, nil }
	lg.mu.Unlock()
	lg.release <- nil
	f.send(sid, "one")
	f.waitIdle(sid)
	if s := f.session(sid); s.GetLastTurn().GetStatus() != apppb.TurnStatus_TURN_STATUS_COMPLETED {
		t.Fatal(s.LastTurn)
	}
	f.eventually("local catalog", func() bool {
		models := loadProviderRow(t, f, id).GetAccountModels()
		return len(models) == 1 && models[0].GetId() == "old"
	})
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, Model: proto.String("old")})
	lg.mu.Lock()
	lg.modelReadHook = nil
	lg.turnHook = func(context.Context, SessionRef, Prompt, Output) (bool, error) { return true, ErrModelUnavailable }
	lg.mu.Unlock()
	f.send(sid, "two")
	f.waitIdle(sid)
	if s := f.session(sid); s.GetLastTurn().GetCode() != "model_unavailable" {
		t.Fatal(s.LastTurn)
	}
	f.eventually("account models after rejection", func() bool {
		models := loadProviderRow(t, f, id).GetAccountModels()
		return len(models) == 1 && models[0].GetId() == id
	})
	lg.mu.Lock()
	defer lg.mu.Unlock()
	if !slices.Equal(lg.modelReads, []string{id, id}) {
		t.Fatal(lg.modelReads)
	}
}

func TestLocalAccountPlanReadsAndProbesAreSequential(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := newLocalAccountGate(&gate{})
		a := New(Offered{ID: "gate", Agent: g})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		a.runCtx = ctx
		srv := openState(a, memStore())
		defer func() { _ = srv.Close() }()

		ids := []string{uri.NewID().String(), uri.NewID().String(), uri.NewID().String()}
		if err := srv.Update(ctx, func(tx state.Tx) error {
			for i, id := range ids {
				row := &apppb.Provider{
					Id:         id,
					Name:       "Acct-" + strconv.Itoa(i+1),
					Agent:      "gate",
					Kind:       apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT,
					Local:      true,
					KeyVersion: newKeyVersion(),
					State:      apppb.AgentState_AGENT_STATE_READY,
				}
				if err := putMessage(tx, providers, id, row); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}

		// 1) limits.read must read local accounts one at a time, never launching all concurrently.
		var planInFlight, planMax, planEntered atomic.Int32
		releasePlan := make(chan struct{})
		g.mu.Lock()
		g.accountPlanFn = func(ctx context.Context, p *Provider, _ bool) ([]*apppb.LimitWindow, error) {
			cur := planInFlight.Add(1)
			for {
				prev := planMax.Load()
				if cur <= prev || planMax.CompareAndSwap(prev, cur) {
					break
				}
			}
			defer planInFlight.Add(-1)
			if planEntered.Add(1) == 1 {
				select {
				case <-releasePlan:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			used := 0.25
			return []*apppb.LimitWindow{{
				Id:           "w-" + p.ID,
				Label:        "5h",
				Kind:         apppb.LimitKind_LIMIT_KIND_FIVE_HOUR,
				UsedFraction: &used,
			}}, nil
		}
		g.mu.Unlock()

		if _, err := (limitsReader{a}).Query(ctx, keywire.Peer{Role: keywire.RoleMember}, nil); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := planEntered.Load(); got != 1 {
			t.Fatalf("concurrent local account plan reads entered = %d, want 1", got)
		}
		if got := planMax.Load(); got != 1 {
			t.Fatalf("max concurrent local account plan reads = %d, want 1", got)
		}
		close(releasePlan)
		synctest.Wait()
		if got := planEntered.Load(); got != 3 || planMax.Load() != 1 {
			t.Fatalf("after release: entered=%d max=%d, want 3 and 1", got, planMax.Load())
		}
		for _, id := range ids {
			if _, ok, err := srv.Get(ctx, limits, id); err != nil || !ok {
				t.Fatalf("limits row missing for %s: ok=%v err=%v", id, ok, err)
			}
		}

		// 2) Overlapping startup (discover=false) and refresh (discover=true) probes
		// must run one local account at a time across the agent generation.
		var probeInFlight, probeMax, probeTotal atomic.Int32
		releaseFirst := make(chan struct{})
		releaseSecond := make(chan struct{})
		g.mu.Lock()
		g.probeFn = func(ctx context.Context, _ string, _ bool) (*apppb.PluginAccountProbeResult, error) {
			cur := probeInFlight.Add(1)
			for {
				prev := probeMax.Load()
				if cur <= prev || probeMax.CompareAndSwap(prev, cur) {
					break
				}
			}
			defer probeInFlight.Add(-1)
			switch probeTotal.Add(1) {
			case 1:
				select {
				case <-releaseFirst:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			case 2:
				select {
				case <-releaseSecond:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return &apppb.PluginAccountProbeResult{Account: g.defaultAccount}, nil
		}
		g.mu.Unlock()

		go a.probeLocalAccounts(ctx, "", false)
		synctest.Wait()
		a.queueLocalAccountProbe("gate")
		synctest.Wait()
		if got := probeMax.Load(); got != 1 {
			t.Fatalf("max concurrent probes while first blocked = %d, want 1", got)
		}
		close(releaseFirst)
		synctest.Wait()
		if got := probeMax.Load(); got != 1 || probeTotal.Load() != 2 {
			t.Fatalf("while second probe blocked: total=%d max=%d, want 2 and 1", probeTotal.Load(), got)
		}
		close(releaseSecond)
		synctest.Wait()
		if got := probeMax.Load(); got != 1 || probeTotal.Load() != 6 {
			t.Fatalf("probes finished: total=%d max=%d, want 6 and 1", probeTotal.Load(), got)
		}
		cancel()
		a.turns.Wait()
		synctest.Wait()
	})
}

func TestStuckLocalAccountDoesNotBlockOthers(t *testing.T) {
	t.Run("plan limits", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			g := newLocalAccountGate(&gate{})
			a := New(Offered{ID: "gate", Agent: g})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			a.runCtx = ctx
			srv := openState(a, memStore())
			defer func() { _ = srv.Close() }()

			ids := []string{uri.NewID().String(), uri.NewID().String()}
			slices.Sort(ids)
			idA, idB := ids[0], ids[1]
			verA, verB := newKeyVersion(), newKeyVersion()
			if err := srv.Update(ctx, func(tx state.Tx) error {
				for i, item := range []struct{ id, ver string }{{idA, verA}, {idB, verB}} {
					row := &apppb.Provider{
						Id:         item.id,
						Name:       "Acct-" + strconv.Itoa(i+1),
						Agent:      "gate",
						Kind:       apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT,
						Local:      true,
						KeyVersion: item.ver,
						State:      apppb.AgentState_AGENT_STATE_READY,
					}
					if err := putMessage(tx, providers, item.id, row); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}

			var callsA, callsB atomic.Int32
			unblockA := make(chan struct{})
			releaseB := make(chan struct{})
			g.mu.Lock()
			g.accountPlanFn = func(_ context.Context, p *Provider, _ bool) ([]*apppb.LimitWindow, error) {
				used := 0.25
				if p.ID == idA {
					if callsA.Add(1) == 1 {
						// Ignore ctx cancellation to simulate a hung plugin RPC.
						<-unblockA
						return []*apppb.LimitWindow{{Id: "w-late-a", Label: "5h", Kind: apppb.LimitKind_LIMIT_KIND_FIVE_HOUR, UsedFraction: &used}}, nil
					}
					return []*apppb.LimitWindow{{Id: "w-fresh-a", Label: "5h", Kind: apppb.LimitKind_LIMIT_KIND_FIVE_HOUR, UsedFraction: &used}}, nil
				}
				callsB.Add(1)
				<-releaseB
				return []*apppb.LimitWindow{{Id: "w-b", Label: "5h", Kind: apppb.LimitKind_LIMIT_KIND_FIVE_HOUR, UsedFraction: &used}}, nil
			}
			g.mu.Unlock()

			// A occupies the single slot and hangs past planReadTimeout.
			a.triggerAccountPlanRead("gate", idA, verA)
			synctest.Wait()
			if got := callsA.Load(); got != 1 {
				t.Fatalf("callsA = %d, want 1", got)
			}

			// Queue B behind stuck A.
			if _, err := (limitsReader{a}).Query(ctx, keywire.Peer{Role: keywire.RoleMember}, nil); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			if got := callsB.Load(); got != 0 {
				t.Fatalf("B entered while A still within timeout: callsB=%d", got)
			}

			// Once A hits planReadTimeout, the slot moves on to B.
			time.Sleep(planReadTimeout)
			synctest.Wait()
			if got := callsB.Load(); got != 1 {
				t.Fatalf("B did not acquire slot after A timed out: callsB=%d", got)
			}

			// Waiting for the slot must not eat B's own planReadTimeout.
			time.Sleep(planReadTimeout - time.Second)
			close(releaseB)
			synctest.Wait()
			if _, ok, err := srv.Get(ctx, limits, idB); err != nil || !ok {
				t.Fatalf("limits row missing for B: ok=%v err=%v", ok, err)
			}

			// While A's first call has not returned, another read must not start for A.
			if _, err := (limitsReader{a}).Query(ctx, keywire.Peer{Role: keywire.RoleMember}, nil); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			if got := callsA.Load(); got != 1 {
				t.Fatalf("stuck account A started a second call: callsA=%d", got)
			}

			// When A's hung call finally returns, its late result must be discarded.
			close(unblockA)
			synctest.Wait()
			if _, ok, err := srv.Get(ctx, limits, idA); err != nil || ok {
				t.Fatalf("late plan result for A was unexpectedly saved: ok=%v err=%v", ok, err)
			}

			// After returning, A can be read again cleanly.
			if _, err := (limitsReader{a}).Query(ctx, keywire.Peer{Role: keywire.RoleMember}, nil); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			if got := callsA.Load(); got != 2 {
				t.Fatalf("A did not recover after stuck call returned: callsA=%d", got)
			}
			if _, ok, err := srv.Get(ctx, limits, idA); err != nil || !ok {
				t.Fatalf("limits row missing for A after recovery: ok=%v err=%v", ok, err)
			}
			cancel()
			a.turns.Wait()
			synctest.Wait()
		})
	})

	t.Run("probes", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			g := newLocalAccountGate(&gate{})
			a := New(Offered{ID: "gate", Agent: g})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			a.runCtx = ctx
			srv := openState(a, memStore())
			defer func() { _ = srv.Close() }()

			ids := []string{uri.NewID().String(), uri.NewID().String()}
			slices.Sort(ids)
			idA, idB := ids[0], ids[1]
			if err := srv.Update(ctx, func(tx state.Tx) error {
				for i, id := range ids {
					row := &apppb.Provider{
						Id:         id,
						Name:       "Acct-" + strconv.Itoa(i+1),
						Agent:      "gate",
						Kind:       apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT,
						Local:      true,
						KeyVersion: newKeyVersion(),
						State:      apppb.AgentState_AGENT_STATE_READY,
					}
					if err := putMessage(tx, providers, id, row); err != nil {
						return err
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}

			var callsA, callsB atomic.Int32
			unblockA := make(chan struct{})
			g.mu.Lock()
			g.probeFn = func(_ context.Context, id string, _ bool) (*apppb.PluginAccountProbeResult, error) {
				if id == idA {
					if callsA.Add(1) == 1 {
						// Ignore ctx cancellation to simulate a hung plugin RPC.
						<-unblockA
						return &apppb.PluginAccountProbeResult{Account: &apppb.AgentAccount{Email: "late@example.com"}}, nil
					}
					return &apppb.PluginAccountProbeResult{Account: &apppb.AgentAccount{Email: "a@example.com"}}, nil
				}
				callsB.Add(1)
				return &apppb.PluginAccountProbeResult{Account: &apppb.AgentAccount{Email: "b@example.com"}}, nil
			}
			g.mu.Unlock()

			go a.probeLocalAccounts(ctx, "gate", false)
			synctest.Wait()
			if callsA.Load() != 1 || callsB.Load() != 0 {
				t.Fatalf("before timeout: callsA=%d callsB=%d, want 1 and 0", callsA.Load(), callsB.Load())
			}

			// After offerTimeout, the slot moves on and B is probed.
			time.Sleep(offerTimeout)
			synctest.Wait()
			if callsB.Load() != 1 {
				t.Fatalf("B was not probed after A timed out: callsB=%d", callsB.Load())
			}
			readEmail := func(id string) string {
				row, ok, err := srv.Get(ctx, providers, id)
				if err != nil || !ok {
					t.Fatalf("read provider %s: ok=%v err=%v", id, ok, err)
				}
				var p apppb.Provider
				if err := proto.Unmarshal(row.Data, &p); err != nil {
					t.Fatal(err)
				}
				return p.GetAccount().GetEmail()
			}
			if got := readEmail(idB); got != "b@example.com" {
				t.Fatalf("B email = %q, want b@example.com", got)
			}

			// Another refresh while A is still stuck skips A and still probes B.
			a.queueLocalAccountProbe("gate")
			synctest.Wait()
			if callsA.Load() != 1 || callsB.Load() != 2 {
				t.Fatalf("while A stuck: callsA=%d callsB=%d, want 1 and 2", callsA.Load(), callsB.Load())
			}

			// Late result from A's hung probe must be discarded.
			close(unblockA)
			synctest.Wait()
			if got := readEmail(idA); got != "" {
				t.Fatalf("late probe result for A was unexpectedly saved: email=%q", got)
			}

			// After returning, A can be probed again cleanly.
			a.queueLocalAccountProbe("gate")
			synctest.Wait()
			if callsA.Load() != 2 || readEmail(idA) != "a@example.com" {
				t.Fatalf("A did not recover after stuck probe returned: callsA=%d email=%q", callsA.Load(), readEmail(idA))
			}
			cancel()
			a.turns.Wait()
			synctest.Wait()
		})
	})
}

type failProviderGetOnceStore struct {
	*state.MemStore
	failID string
	armed  atomic.Bool
}

type failProviderGetTx struct {
	state.StoreTx
	store *failProviderGetOnceStore
}

func (tx failProviderGetTx) Get(col, id string) (state.Row, bool, error) {
	if col == providers && id == tx.store.failID && tx.store.armed.CompareAndSwap(true, false) {
		return state.Row{}, false, errors.New("injected provider read error")
	}
	return tx.StoreTx.Get(col, id)
}

func (s *failProviderGetOnceStore) Update(ctx context.Context, fn func(state.StoreTx) error) error {
	return s.MemStore.Update(ctx, func(tx state.StoreTx) error {
		return fn(failProviderGetTx{StoreTx: tx, store: s})
	})
}

func TestLimitsReadMidTxFailureLeavesNoStuckPlan(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ids := []string{uri.NewID().String(), uri.NewID().String()}
		slices.Sort(ids)
		idB := ids[1]

		store := &failProviderGetOnceStore{MemStore: memStore(), failID: idB}
		g := newLocalAccountGate(&gate{})
		a := New(Offered{ID: "gate", Agent: g})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		a.runCtx = ctx
		srv := openState(a, store)
		defer func() { _ = srv.Close() }()

		if err := srv.Update(ctx, func(tx state.Tx) error {
			for i, id := range ids {
				row := &apppb.Provider{
					Id:         id,
					Name:       "Acct-" + strconv.Itoa(i+1),
					Agent:      "gate",
					Kind:       apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT,
					Local:      true,
					KeyVersion: newKeyVersion(),
					State:      apppb.AgentState_AGENT_STATE_READY,
				}
				if err := putMessage(tx, providers, id, row); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}

		var calls atomic.Int32
		g.mu.Lock()
		g.accountPlanFn = func(_ context.Context, p *Provider, _ bool) ([]*apppb.LimitWindow, error) {
			calls.Add(1)
			used := 0.25
			return []*apppb.LimitWindow{{
				Id:           "w-" + p.ID,
				Label:        "5h",
				Kind:         apppb.LimitKind_LIMIT_KIND_FIVE_HOUR,
				UsedFraction: &used,
			}}, nil
		}
		g.mu.Unlock()

		// Fail midway through limits.read after A has been scanned and before B finishes.
		store.armed.Store(true)
		if _, err := (limitsReader{a}).Query(ctx, keywire.Peer{Role: keywire.RoleMember}, nil); err == nil {
			t.Fatal("expected limits.read to fail on injected mid-tx error")
		}
		synctest.Wait()
		if got := calls.Load(); got != 0 {
			t.Fatalf("plan reads started despite failed tx: calls=%d", got)
		}
		a.plans.mu.Lock()
		leaked := len(a.plans.plans)
		a.plans.mu.Unlock()
		if leaked != 0 {
			t.Fatalf("failed tx leaked %d entries in plans", leaked)
		}

		// Subsequent limits.read succeeds for both A and B.
		if _, err := (limitsReader{a}).Query(ctx, keywire.Peer{Role: keywire.RoleMember}, nil); err != nil {
			t.Fatalf("retry limits.read: %v", err)
		}
		synctest.Wait()
		if got := calls.Load(); got != 2 {
			t.Fatalf("retry calls = %d, want 2", got)
		}
		for _, id := range ids {
			if _, ok, err := srv.Get(ctx, limits, id); err != nil || !ok {
				t.Fatalf("limits row missing for %s after retry: ok=%v err=%v", id, ok, err)
			}
		}
		cancel()
		a.turns.Wait()
		synctest.Wait()
	})
}
