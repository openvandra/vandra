package app

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	pid    = "sessionaaaaaaaaaaaaaaaaaaa"
	secret = "sk-test-0000000000000000wxyz"
)

func seenProvider(p *Provider) string {
	if p == nil {
		return ""
	}
	b, err := os.ReadFile(p.SecretFile)
	if err != nil {
		return p.ID + ":" + err.Error()
	}
	return p.ID + ":" + p.BaseURL + ":" + string(b)
}

// providedGate can use endpoints of the Responses API.
type providedGate struct{ modeledGate }

func (providedGate) ProviderDialects() []string { return []string{"openai.responses"} }
func (providedGate) ClaudeAccount() bool        { return false }

func newProvidedFixture(t *testing.T) *fixture {
	secrets := filepath.Join(t.TempDir(), "secrets")
	return waitModels(t, newFixtureWith(t, func(g *gate) Agent { return providedGate{modeledGate{g}} }, func(a *App) { a.Secrets = secrets }))
}

func manualTarget(base string, mode apppb.BaseMode) *apppb.ProviderTarget {
	return &apppb.ProviderTarget{Target: &apppb.ProviderTarget_Manual{Manual: &apppb.ManualTarget{BaseUrl: base, Mode: mode}}}
}

func catalogTarget(c *apppb.CatalogTarget) *apppb.ProviderTarget {
	return &apppb.ProviderTarget{Target: &apppb.ProviderTarget_Catalog{Catalog: c}}
}

const (
	dMessages  = "anthropic.messages"
	dResponses = "openai.responses"
)

// endpoint is a relay at its root, used through both dialects, offering
// models through each.
func endpoint(models ...string) *apppb.SaveProvider {
	m := &apppb.SaveProvider{Id: pid, Name: "Relay", Kind: apppb.ProviderKind_PROVIDER_KIND_ENDPOINT,
		Target: manualTarget("https://relay.example/", apppb.BaseMode_BASE_MODE_ROOT), Dialects: []string{dMessages, dResponses}, Secret: secret}
	if len(models) > 0 {
		m.ModelMode = apppb.ProviderModelMode_PROVIDER_MODEL_MODE_PICKED
		m.Models = map[string]*apppb.ModelIds{dMessages: {Ids: models}, dResponses: {Ids: models}}
	}
	return m
}

func (f *fixture) providerRow() *apppb.Provider {
	p := &apppb.Provider{}
	if err := proto.Unmarshal(f.rows(providers)[pid], p); err != nil {
		f.t.Fatal(err)
	}
	return p
}

// storedProvider is f's provider id, nil if none.
func (f *fixture) storedProvider(id string) *apppb.Provider {
	b, ok := f.rows(providers)[id]
	if !ok {
		return nil
	}
	p := &apppb.Provider{}
	if err := proto.Unmarshal(b, p); err != nil {
		f.t.Fatal(err)
	}
	return p
}

// keyPath is the file f keeps provider id's key in, "" for none.
func (f *fixture) keyPath(id string) string {
	if p := f.storedProvider(id); p != nil {
		return f.app.keyFile(p)
	}
	return ""
}

// keysKept are the names of the key files f keeps.
func (f *fixture) keysKept() []string {
	files, err := f.app.keyFiles()
	if err != nil {
		f.t.Fatal(err)
	}
	return slices.Sorted(maps.Keys(files))
}

func TestProviderSecretsStayOffTheStore(t *testing.T) {
	f := newProvidedFixture(t)
	f.must("provider.save", endpoint())
	for _, c := range []string{providers, agents} {
		for _, b := range f.rows(c) {
			if bytes.Contains(b, []byte(secret)) || bytes.Contains(b, []byte(secret[4:20])) {
				t.Fatalf("%s holds the secret", c)
			}
		}
	}
	p := f.providerRow()
	if p.GetKeyHint() != "…wxyz" || p.GetTarget().GetManual().GetBaseUrl() != "https://relay.example/" {
		t.Fatalf("provider %v", p)
	}
	st, err := os.Stat(f.keyPath(pid))
	if err != nil || !privateMode(st.Mode()) {
		t.Fatalf("secret file %v %v", st, err)
	}
	// Saved again without a secret, it keeps the one it has.
	m := endpoint()
	m.Name, m.Secret = "Renamed", ""
	f.must("provider.save", m)
	if b, _ := os.ReadFile(f.keyPath(pid)); string(b) != secret || f.providerRow().GetKeyHint() != "…wxyz" {
		t.Fatalf("secret %q after a save without one", b)
	}
	// A short secret shows none of itself.
	m.Secret = "short-key"
	f.must("provider.save", m)
	if f.providerRow().GetKeyHint() != "" {
		t.Fatal("a short secret was hinted")
	}
}

func TestTurnsUseTheProviderChosen(t *testing.T) {
	f := newProvidedFixture(t)
	f.must("provider.save", endpoint())
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: sid, Title: "t", Cwd: t.TempDir(), Provider: pid, Model: "big"})
	f.must("session.send", send("one"))
	f.started("one")
	f.agent.release <- nil
	f.waitIdle(sid)
	// Back to the agent's own.
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, Provider: proto.String(""), Model: proto.String(""), Effort: proto.String("")})
	f.must("session.send", send("two"))
	f.started("two")
	f.agent.release <- nil
	f.waitIdle(sid)
	// The agent is given the base URL of the dialect it speaks.
	equal(t, f.agent.providers, pid+":https://relay.example/v1:"+secret, "")
	equal(t, f.agent.models, "big/", "/")
	// What the relay charges is its own.
	if !f.turn(1).GetUnpriced() || f.turn(2).GetUnpriced() {
		t.Fatalf("turns unpriced: %v, %v", f.turn(1).GetUnpriced(), f.turn(2).GetUnpriced())
	}
}

func TestProviderModelsReplaceTheAgents(t *testing.T) {
	f := newProvidedFixture(t)
	create(f)
	saved := endpoint("kimi-k2", "glm-4.6")
	saved.Models[dMessages] = &apppb.ModelIds{Ids: []string{"claude-x"}}
	f.must("provider.save", saved)
	f.reject("invalid", "session.update", &apppb.UpdateSession{SessionId: sid, Provider: proto.String(pid), Model: proto.String("big"), Effort: proto.String("low")})
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, Provider: proto.String(pid), Model: proto.String("glm-4.6"), Effort: proto.String("")})
	// None named, it is the provider's first through the agent's API, never
	// a default.
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, Provider: proto.String(pid), Model: proto.String(""), Effort: proto.String("")})
	if s := f.session(sid); s.GetProvider() != pid || s.GetModel() != "kimi-k2" {
		t.Fatalf("session %v", s)
	}
}

func TestAProvidersModelIsNamedNotTheAgentsDefault(t *testing.T) {
	f := newProvidedFixture(t)
	create(f)
	// A provider listing none: the agent's own models, its default named.
	f.must("provider.save", endpoint())
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, Provider: proto.String(pid), Model: proto.String(""), Effort: proto.String("")})
	if s := f.session(sid); s.GetModel() != "big" {
		t.Fatalf("model %q", s.GetModel())
	}
	if got := namedDefault([]*apppb.Model{{StandsFor: "Opus"}, {Id: "sonnet", Name: "Sonnet"}, {Id: "opus", Name: "Opus"}}); got != "opus" {
		t.Fatalf("default stands for %q", got)
	}
	// Back to the agent's own, its default is the agent's to choose.
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, Provider: proto.String(""), Model: proto.String(""), Effort: proto.String("")})
	if s := f.session(sid); s.GetProvider() != "" || s.GetModel() != "" {
		t.Fatalf("session %v", s)
	}
}

func TestRemovedProviderFailsTheNextTurn(t *testing.T) {
	f := newProvidedFixture(t)
	f.must("provider.save", endpoint())
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: sid, Title: "t", Cwd: t.TempDir(), Provider: pid})
	f.must("provider.delete", &apppb.DeleteProvider{Id: pid, Expected: f.providerRevision(pid)})
	if left := f.keysKept(); len(left) != 0 {
		t.Fatalf("secret left behind: %v", left)
	}
	f.must("session.send", send("one"))
	f.waitIdle(sid)
	if got := f.lastTurn(sid); got != "TURN_STATUS_FAILED"+goneProvider {
		t.Fatalf("last turn %s", got)
	}
	if len(f.agent.providers) != 0 {
		t.Fatal("the agent ran a turn")
	}
	if got := f.session(sid).GetLastTurn(); got.GetCode() != "provider_unavailable" || got.GetProviderName() != "" || f.turn(1).GetOutcome().GetCode() != got.GetCode() {
		t.Fatalf("provider recovery not recorded: %v", got)
	}
}

// A save moving an endpoint, with a new key, while an agent holds its old
// target leaves that agent no way to read the new key.
func TestAnAgentKeepsTheKeyItsTargetWasSavedWith(t *testing.T) {
	f := newProvidedFixture(t)
	f.must("provider.save", endpoint())
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: sid, Title: "t", Cwd: t.TempDir(), Provider: pid})
	f.must("session.send", send("one"))
	f.started("one")
	moved := endpoint()
	moved.Target, moved.Secret = manualTarget("https://moved.example/", apppb.BaseMode_BASE_MODE_ROOT), "sk-test-5555555555555555qrst"
	f.must("provider.save", moved)
	if b, err := os.ReadFile(f.agent.keyFiles[0]); err == nil && string(b) != secret {
		t.Fatalf("the old target's key file holds %q", b)
	}
	// The key replaced is removed, the one saved kept.
	f.eventually("the replaced key removed", func() bool {
		_, err := os.Stat(f.agent.keyFiles[0])
		return os.IsNotExist(err) && slices.Equal(f.keysKept(), []string{filepath.Base(f.keyPath(pid))})
	})
	f.agent.release <- nil
	f.waitIdle(sid)
	f.must("session.send", send("two"))
	f.started("two")
	f.agent.release <- nil
	f.waitIdle(sid)
	equal(t, f.agent.providers, pid+":https://relay.example/v1:"+secret, pid+":https://moved.example/v1:"+moved.Secret)
	f.must("provider.delete", &apppb.DeleteProvider{Id: pid, Expected: f.providerRevision(pid)})
	if left := f.keysKept(); len(left) != 0 {
		t.Fatalf("left behind %v", left)
	}
}

const goneProvider = "This provider is unavailable"

func TestProvidersServeEveryAgentOfTheirDialects(t *testing.T) {
	f := newProvidedFixture(t)
	create(f)
	// Used only through a dialect the agent does not speak, the provider
	// is not its.
	m := endpoint()
	m.Dialects = []string{dMessages}
	f.must("provider.save", m)
	f.reject("invalid", "session.update", &apppb.UpdateSession{SessionId: sid, Provider: proto.String(pid), Model: proto.String(""), Effort: proto.String("")})
	m.Dialects = []string{dMessages, dResponses}
	f.must("provider.save", m)
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, Provider: proto.String(pid), Model: proto.String(""), Effort: proto.String("")})
	// Once it is no longer used through the agent's dialect, the next turn
	// fails.
	m.Dialects = []string{dMessages}
	f.must("provider.save", m)
	f.must("session.send", send("one"))
	f.waitIdle(sid)
	if got := f.lastTurn(sid); got != "TURN_STATUS_FAILED"+goneProvider {
		t.Fatalf("last turn %s", got)
	}
	if got := f.session(sid).GetLastTurn(); got.GetCode() != "provider_unavailable" || got.GetProviderName() != "Relay" {
		t.Fatalf("missing provider name and recovery code: %v", got)
	}
	f.reject("invalid", "session.update", &apppb.UpdateSession{SessionId: sid, Provider: proto.String(pid), Model: proto.String(""), Effort: proto.String("")})
	if f.session(sid).GetLastTurn() == nil {
		t.Fatal("a rejected selection cleared the failure")
	}
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, Provider: proto.String(""), Model: proto.String(""), Effort: proto.String("")})
	if f.session(sid).GetLastTurn() != nil {
		t.Fatal("a working selection kept the failure")
	}
	// An agent that cannot use providers has none.
	dir := t.TempDir()
	plain := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Secrets = dir })
	plain.must("provider.save", endpoint())
	create(plain)
	plain.reject("invalid", "session.update", &apppb.UpdateSession{SessionId: sid, Provider: proto.String(pid), Model: proto.String(""), Effort: proto.String("")})
}

func TestInvalidProvidersAreRefused(t *testing.T) {
	f := newProvidedFixture(t)
	bad := map[string]func(*apppb.SaveProvider){
		"id":          func(m *apppb.SaveProvider) { m.Id = "x" },
		"no name":     func(m *apppb.SaveProvider) { m.Name = " " },
		"kind":        func(m *apppb.SaveProvider) { m.Kind = 9 },
		"account url": func(m *apppb.SaveProvider) { m.Kind = apppb.ProviderKind_PROVIDER_KIND_ACCOUNT },
		"no target":   func(m *apppb.SaveProvider) { m.Target = nil },
		"no dialect":  func(m *apppb.SaveProvider) { m.Dialects = nil },
		"dialect":     func(m *apppb.SaveProvider) { m.Dialects = []string{"openai.images"} },
		"no mode":     func(m *apppb.SaveProvider) { m.Target = manualTarget("https://relay.example", 0) },
		"scheme":      func(m *apppb.SaveProvider) { m.Target = manualTarget("file:///etc", apppb.BaseMode_BASE_MODE_ROOT) },
		"userinfo": func(m *apppb.SaveProvider) {
			m.Target = manualTarget("https://u:p@relay.example", apppb.BaseMode_BASE_MODE_ROOT)
		},
		"query": func(m *apppb.SaveProvider) {
			m.Target = manualTarget("https://relay.example/?key=1", apppb.BaseMode_BASE_MODE_ROOT)
		},
		"no version": func(m *apppb.SaveProvider) {
			m.Target = manualTarget("https://relay.example", apppb.BaseMode_BASE_MODE_CHECKED)
		},
		"official": func(m *apppb.SaveProvider) {
			m.Target = manualTarget("https://api.openai.com/v1", apppb.BaseMode_BASE_MODE_EXACT)
		},
		"provider":  func(m *apppb.SaveProvider) { m.Target = catalogTarget(&apppb.CatalogTarget{Provider: "no-such"}) },
		"no secret": func(m *apppb.SaveProvider) { m.Secret = "" },
		"two lines": func(m *apppb.SaveProvider) { m.Secret = "a\nb" },
		"spaces":    func(m *apppb.SaveProvider) { m.Secret = " sk " },
		"model": func(m *apppb.SaveProvider) {
			m.Models = map[string]*apppb.ModelIds{dResponses: {Ids: []string{"has space"}}}
		},
		"model's dialect": func(m *apppb.SaveProvider) {
			m.Dialects, m.Models = []string{dResponses}, map[string]*apppb.ModelIds{dMessages: {Ids: []string{"claude-x"}}}
		},
	}
	for name, change := range bad {
		m := endpoint()
		change(m)
		f.reject("invalid", "provider.save", m)
		if len(f.rows(providers)) != 0 || f.app.providerCount() != 0 {
			t.Fatalf("%s: saved", name)
		}
	}
	// A provider changes kind only with the secret of the new kind.
	f.must("provider.save", endpoint())
	account := &apppb.SaveProvider{Id: pid, Name: "Relay", Kind: apppb.ProviderKind_PROVIDER_KIND_ACCOUNT}
	f.reject("invalid", "provider.save", account)
	account.Secret = "sk-ant-oat-0000000000000000"
	f.must("provider.save", account)
	f.must("provider.delete", &apppb.DeleteProvider{Id: pid, Expected: f.providerRevision(pid)})
	// Nor can a session pick a provider that is not there.
	create(f)
	f.reject("invalid", "session.update", &apppb.UpdateSession{SessionId: sid, Provider: proto.String(pid), Model: proto.String(""), Effort: proto.String("")})
}

func first(tp turnPrice, _ bool) turnPrice { return tp }

func TestCatalogTargetsArePricedAndRelaysOnlyByReference(t *testing.T) {
	f := newProvidedFixture(t)
	none := func(string) *apppb.Provider { return nil }
	m := endpoint()
	m.Target, m.Dialects = catalogTarget(&apppb.CatalogTarget{Provider: "openai"}), []string{dResponses}
	f.must("provider.save", m)
	p, err := f.app.reached(f.providerRow(), dResponses)
	if err != nil || p.BaseURL != "https://api.openai.com/v1" || p.CatalogProvider != "openai" || first(providerPrice(f.providerRow(), none)) != (turnPrice{at: "openai"}) {
		t.Fatalf("catalogued provider %+v %v", p, err)
	}
	// A relay is not priced unless its reference is set.
	f.must("provider.save", endpoint())
	if got := first(providerPrice(f.providerRow(), none)); got != (turnPrice{unpriced: true}) {
		t.Fatalf("relay priced %+v", got)
	}
	ref := endpoint()
	ref.Target.GetManual().PriceReference = &apppb.PriceReference{By: &apppb.PriceReference_Catalog{Catalog: "no-such-provider"}}
	f.reject("invalid", "provider.save", ref)
	ref.Target.GetManual().PriceReference = &apppb.PriceReference{By: &apppb.PriceReference_Catalog{Catalog: "openai"}}
	f.must("provider.save", ref)
	if got := first(providerPrice(f.providerRow(), none)); got != (turnPrice{at: "openai", estimate: true}) {
		t.Fatalf("relay at a reference priced %+v", got)
	}
	ref.Target.GetManual().PriceReference = &apppb.PriceReference{By: &apppb.PriceReference_Publisher{Publisher: true}}
	f.must("provider.save", ref)
	if got := first(providerPrice(f.providerRow(), none)); got != (turnPrice{publisher: true, estimate: true}) {
		t.Fatalf("relay by publisher priced %+v", got)
	}
	if got := first(providerPrice(&apppb.Provider{Kind: apppb.ProviderKind_PROVIDER_KIND_ACCOUNT}, none)); got != (turnPrice{}) {
		t.Errorf("an account is priced %+v, not as the agent reports", got)
	}
}

func TestBridgesArePricedAsTheAnsweringSignIn(t *testing.T) {
	relay := &apppb.Provider{Id: "relay", Kind: apppb.ProviderKind_PROVIDER_KIND_ENDPOINT, Target: manualTarget("https://relay.example/", apppb.BaseMode_BASE_MODE_ROOT)}
	deepseek := &apppb.Provider{Id: "ds", Kind: apppb.ProviderKind_PROVIDER_KIND_ENDPOINT, Target: catalogTarget(&apppb.CatalogTarget{Provider: "deepseek"})}
	account := &apppb.Provider{Id: "acct", Kind: apppb.ProviderKind_PROVIDER_KIND_ACCOUNT}
	all := map[string]*apppb.Provider{"relay": relay, "ds": deepseek, "acct": account}
	find := func(id string) *apppb.Provider { return all[id] }
	for _, tc := range []struct {
		name   string
		bridge *apppb.Provider
		want   turnPrice
		known  bool
	}{
		{"own sign-in", &apppb.Provider{Engine: "claude"}, turnPrice{publisher: true}, true},
		{"an account", &apppb.Provider{Engine: "claude", EngineProvider: "acct"}, turnPrice{publisher: true}, true},
		{"a catalog endpoint", &apppb.Provider{Engine: "pi", EngineProvider: "ds"}, turnPrice{at: "deepseek"}, true},
		{"a relay", &apppb.Provider{Engine: "pi", EngineProvider: "relay"}, turnPrice{unpriced: true}, true},
		// Deleted, or not synced yet: never priced at public prices.
		{"a provider not held", &apppb.Provider{Engine: "codex", EngineProvider: "elsewhere"}, turnPrice{}, false},
		// Of another Network, never seen: an estimate.
		{"an Exit's provider", &apppb.Provider{Engine: "codex", ExitId: "e", EngineProvider: "ds"}, turnPrice{publisher: true, estimate: true}, true},
		{"an Exit's own sign-in", &apppb.Provider{Engine: "claude", ExitId: "e"}, turnPrice{publisher: true, estimate: true}, true},
	} {
		tc.bridge.Kind = apppb.ProviderKind_PROVIDER_KIND_BRIDGE
		if got, known := providerPrice(tc.bridge, find); got != tc.want || known != tc.known {
			t.Errorf("a bridge to %s is priced %+v (known %v), want %+v (%v)", tc.name, got, known, tc.want, tc.known)
		}
	}
}

func TestANodeKeepsAtMost32Providers(t *testing.T) {
	f := newProvidedFixture(t)
	for i := range maxProviders + 1 {
		m := endpoint()
		m.Id = uri.NewID().String()
		if i == maxProviders {
			f.reject("invalid", "provider.save", m)
			return
		}
		f.must("provider.save", m)
	}
}

// bareProvidedGate offers no models of its own, as an agent with no
// sign-in of its own may.
type bareProvidedGate struct{ *gate }

func (bareProvidedGate) ProviderDialects() []string { return []string{"openai.responses"} }
func (bareProvidedGate) ClaudeAccount() bool        { return false }

func TestAModelIsNamedForAProviderListingNone(t *testing.T) {
	secrets := filepath.Join(t.TempDir(), "secrets")
	f := newFixtureWith(t, func(g *gate) Agent { return bareProvidedGate{g} }, func(a *App) { a.Secrets = secrets })
	create(f)
	f.must("provider.save", endpoint())
	f.reject("invalid", "session.update", &apppb.UpdateSession{SessionId: sid, Provider: proto.String(pid), Model: proto.String(""), Effort: proto.String("")})
	f.reject("invalid", "session.update", &apppb.UpdateSession{SessionId: sid, Model: proto.String("gpt-x"), Provider: proto.String(""), Effort: proto.String("")})
	f.must("session.update", &apppb.UpdateSession{SessionId: sid, Provider: proto.String(pid), Model: proto.String("gpt-x"), Effort: proto.String("")})
	if s := f.session(sid); s.GetProvider() != pid || s.GetModel() != "gpt-x" {
		t.Fatalf("session %v", s)
	}
}

// keyless is a local server taking no key.
func keyless() *apppb.SaveProvider {
	m := endpoint()
	m.Target, m.Secret, m.NoKey = manualTarget("http://127.0.0.1:3425", apppb.BaseMode_BASE_MODE_ROOT), "", true
	return m
}

// A relay or local server taking no key is saved without one, and its
// agents are still given one to send, which it ignores; a catalogued
// provider always takes its key.
func TestAnEndpointTakingNoKeyIsSavedWithoutOne(t *testing.T) {
	f := newProvidedFixture(t)
	f.must("provider.save", keyless())
	row := f.providerRow()
	if !row.GetNoKey() || row.GetKeyHint() != "" {
		t.Fatalf("provider %v", row)
	}
	p, err := f.app.reached(row, dResponses)
	if err != nil {
		t.Fatal(err)
	}
	if got := seenProvider(p); got != pid+":http://127.0.0.1:3425/v1:"+noKeySecret {
		t.Fatalf("agent given %q", got)
	}
	catalogued := keyless()
	catalogued.Target = catalogTarget(&apppb.CatalogTarget{Provider: "deepseek"})
	catalogued.Dialects = []string{dMessages}
	f.reject("invalid", "provider.save", catalogued)
	withKey := keyless()
	withKey.Secret = secret
	f.reject("invalid", "provider.save", withKey)
	// Taking a key again, it needs one.
	taking := keyless()
	taking.NoKey = false
	f.reject("invalid", "provider.save", taking)
	taking.Secret = secret
	f.must("provider.save", taking)
	if f.providerRow().GetNoKey() || f.heldKey(pid) != secret {
		t.Fatalf("provider %v, key %q", f.providerRow(), f.heldKey(pid))
	}
}

func (f *fixture) providerRevision(id string) *apppb.ProviderRevision {
	p := f.storedProvider(id)
	if p == nil {
		f.t.Fatalf("missing provider %s", id)
	}
	return &apppb.ProviderRevision{UpdatedMs: p.GetUpdatedMs(), KeyVersion: p.GetKeyVersion()}
}

func TestStaleProviderCleanupPreservesTheNewCopyAndItsKey(t *testing.T) {
	f := newProvidedFixture(t)
	f.must("provider.save", localEndpoint())
	old := f.providerRevision(pid)
	f.must("provider.delete", &apppb.DeleteProvider{Id: pid, Expected: old})
	restored := localEndpoint()
	restored.Secret = "synthetic-reverse-move-key"
	f.must("provider.save", restored)
	current := f.storedProvider(pid)
	key := f.keyPath(pid)
	f.reject("conflict", "provider.delete", &apppb.DeleteProvider{Id: pid, Expected: old})
	if !proto.Equal(current, f.storedProvider(pid)) {
		t.Fatal("stale cleanup changed the provider")
	}
	if b, err := os.ReadFile(key); err != nil || string(b) != restored.Secret {
		t.Fatalf("stale cleanup damaged the new key: %v", err)
	}
	f.reject("conflict", "provider.delete", &apppb.DeleteProvider{Id: pid})
	f.must("provider.delete", &apppb.DeleteProvider{Id: pid, Expected: f.providerRevision(pid)})
	if f.storedProvider(pid) != nil {
		t.Fatal("matching cleanup kept the provider")
	}
}
