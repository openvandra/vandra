package app

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"github.com/Bowl42/vandra/internal/app/internal/uri"
)

// newBridgedFixture has session A run through a bridge to another Node,
// and the Network's default for started sessions run through a provider
// of this Node instead.
func newBridgedFixture(t *testing.T) (*fixture, string) {
	f := waitModels(t, newFixtureWith(t, func(g *gate) Agent {
		return modeledCaller{&caller{gate: g, hold: make(chan struct{})}}
	}, func(a *App) {
		dir := t.TempDir()
		a.Secrets, a.BridgesAddr = filepath.Join(dir, "secrets"), filepath.Join(dir, "bridges.addr")
	}))
	f.must("session.create", &apppb.CreateSession{Agent: "gate", Id: sidA, Title: "a", Cwd: t.TempDir()})
	f.must("provider.save", endpoint())
	bridge := uri.NewID().String()
	f.must("provider.save", &apppb.SaveProvider{Id: bridge, Name: "There", Kind: apppb.ProviderKind_PROVIDER_KIND_BRIDGE,
		Node: keywire.NodeID{7}.String(), Engine: "gate"})
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sidA)
		if err != nil {
			return err
		}
		s.Provider, s.Model = bridge, "there-model"
		return saveSession(tx, s)
	}); err != nil {
		t.Fatal(err)
	}
	f.must("child_defaults.save", &apppb.SaveChildDefaults{Defaults: &apppb.ChildDefaults{Agents: []*apppb.AgentDefault{
		{Agent: "gate", Model: &apppb.DefaultModel{Provider: pid, Model: "net-model"}},
	}}})
	return f, bridge
}

func TestSessionsABridgedSessionStartsGoThroughItsBridge(t *testing.T) {
	f, bridge := newBridgedFixture(t)
	got := f.call(sidA, "session_start", map[string]any{"prompt": "go", "wait_seconds": 4})
	p, err := uri.Parse(got["session"].(string))
	if err != nil {
		t.Fatalf("start: %v", got)
	}
	if s := f.session(p.Session.String()); s.GetProvider() != bridge || s.GetModel() != "there-model" {
		t.Fatalf("the child runs through %q on %q, not the bridge", s.GetProvider(), s.GetModel())
	}
	// A model named alone runs through the bridge too, not the default's
	// provider.
	got = f.call(sidA, "session_start", map[string]any{"prompt": "go", "model": "net-model", "wait_seconds": 4})
	if p, err = uri.Parse(got["session"].(string)); err != nil {
		t.Fatalf("start: %v", got)
	}
	if s := f.session(p.Session.String()); s.GetProvider() != bridge || s.GetModel() != "net-model" {
		t.Fatalf("a model named alone runs through %q on %q, not the bridge", s.GetProvider(), s.GetModel())
	}
	// Named by the agent, a way off the bridge's Node is refused.
	before := len(f.rows(sessions))
	f.send(sidA, `call session_start {"prompt":"go","provider":"own","wait_seconds":0}`)
	f.waitIdle(sidA)
	if said := f.said(sidA); !strings.Contains(said, "refused (forbidden)") || len(f.rows(sessions)) != before {
		t.Fatalf("A said %q", said)
	}
}

func TestAnAgentKeepsABridgedSessionOnItsBridge(t *testing.T) {
	f, bridge := newBridgedFixture(t)
	f.send(sidA, `call session_update {"provider":"Relay","model":"net-model"}`)
	f.waitIdle(sidA)
	if said := f.said(sidA); !strings.Contains(said, "forbidden") || f.session(sidA).GetProvider() != bridge {
		t.Fatalf("A said %q and runs through %q", said, f.session(sidA).GetProvider())
	}
}
