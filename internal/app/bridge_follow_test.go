package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"github.com/Bowl42/vandra/internal/app/internal/uri"
)

// reachableBridgeNodes lets the synthetic agent use its remote bridge;
// no model request is sent by this fixture.
type reachableBridgeNodes struct{}

func (reachableBridgeNodes) Self() (keywire.NetworkID, keywire.NodeID) {
	return keywire.NetworkID{}, keywire.NodeID{1}
}
func (reachableBridgeNodes) SelfName() string   { return "Synthetic" }
func (reachableBridgeNodes) Others() []NodeInfo { return nil }
func (reachableBridgeNodes) Client(context.Context, keywire.NodeID) (*state.Client, error) {
	return &state.Client{}, nil
}

// newBridgedFixture has session A run through a bridge to another Node,
// and the Network's default for started sessions run through a provider
// of this Node instead.
func newBridgedFixture(t *testing.T) (*fixture, string) {
	f := waitModels(t, newFixtureWith(t, func(g *gate) Agent {
		return modeledCaller{&caller{gate: g, hold: make(chan struct{})}}
	}, func(a *App) {
		g := &gate{dir: t.TempDir(), started: make(chan string, 1), release: make(chan error, 1)}
		a.gens.register(Offered{ID: "other", Name: "Other", Agent: modeledCaller{&caller{gate: g, hold: make(chan struct{})}}}, "")
		dir := t.TempDir()
		a.Secrets, a.BridgesAddr = filepath.Join(dir, "secrets"), filepath.Join(dir, "bridges.addr")
		a.Nodes = reachableBridgeNodes{}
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
	for _, provider := range []string{"own", "Relay"} {
		f.send(sidA, `call session_start {"prompt":"go","provider":"`+provider+`","wait_seconds":0}`)
		f.waitIdle(sidA)
		if said := f.said(sidA); !strings.Contains(said, "refused (forbidden)") || len(f.rows(sessions)) != before {
			t.Fatalf("with provider %s, A said %q", provider, said)
		}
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

func TestBridgedStartsInheritAcrossAgentsAndCopies(t *testing.T) {
	f, bridge := newBridgedFixture(t)
	f.must("start.settings", &apppb.StartSettings{Auto: true, Choices: []*apppb.StartChoice{{Agent: "other", Provider: pid, Model: "net-model"}}})
	f.must("child_defaults.save", &apppb.SaveChildDefaults{Defaults: &apppb.ChildDefaults{Agent: "other"}})
	got := f.call(sidA, "session_start", map[string]any{"prompt": "go", "wait_seconds": 4})
	p, err := uri.Parse(got["session"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if s := f.session(p.Session.String()); s.GetAgent() != "other" || s.GetProvider() != bridge || s.GetModel() != "there-model" {
		t.Fatalf("cross-agent child: %v", s)
	}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, p.Session.String())
		if err != nil {
			return err
		}
		s.Native = "synthetic-transcript"
		return saveSession(tx, s)
	}); err != nil {
		t.Fatal(err)
	}
	got = f.call(sidA, "session_start", map[string]any{"prompt": "go", "from": got["session"], "wait_seconds": 4})
	p, err = uri.Parse(got["session"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if s := f.session(p.Session.String()); s.GetProvider() != bridge || s.GetModel() != "there-model" || s.GetForkFrom() == "" {
		t.Fatalf("copied child: %v", s)
	}
}

func TestBridgedStartsRespectViaAndRejectUnavailableRoutes(t *testing.T) {
	one, _, _, twoNodes := bridgeNodes(t)
	bridge, _ := bridgeTo(t, one, twoNodes.self, "gate", "")
	if err := one.srv.Update(one.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sidA)
		if err != nil {
			return err
		}
		s.Provider, s.Model = bridge, "m-1"
		return saveSession(tx, s)
	}); err != nil {
		t.Fatal(err)
	}
	got := one.call(sidA, "session_start", map[string]any{"prompt": "go", "via": map[string]any{"node": "two", "agent": "gate", "provider": "Relay"}, "wait_seconds": 4})
	p, err := uri.Parse(got["session"].(string))
	if err != nil {
		t.Fatal(err)
	}
	explicit, _ := bridgeTo(t, one, twoNodes.self, "gate", relay)
	if s := one.session(p.Session.String()); s.GetProvider() != explicit {
		t.Fatalf("explicit via: %v", s)
	}
	before := len(one.rows(sessions))
	for _, tc := range []struct{ args, want string }{
		{`"via":{"node":"three","agent":"gate"}`, "no Node three"},
		{`"via":{"node":"two","agent":"gate","provider":"Account"}`, "no provider Account"},
		{`"permission":"full"`, "refused (forbidden)"},
		{`"provider":"missing"`, "no provider missing"},
	} {
		one.send(sidA, fmt.Sprintf(`call session_start {"prompt":"go",%s}`, tc.args))
		one.waitIdle(sidA)
		if said := one.said(sidA); !strings.Contains(said, tc.want) || len(one.rows(sessions)) != before {
			t.Fatalf("%s: %s", tc.args, said)
		}
	}
}
