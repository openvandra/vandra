package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/uri"
	"github.com/Bowl42/vandra/internal/apppb"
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
	f.must("childDefaults.save", &apppb.SaveChildDefaults{Defaults: &apppb.ChildDefaults{Agents: []*apppb.AgentDefault{
		{Agent: "gate", Model: &apppb.DefaultModel{Provider: pid, Model: "net-model"}},
	}}})
	return f, bridge
}

// A session a bridged one starts is a session of its own, chosen as any
// other started session's: by the defaults for started sessions, or what
// the agent names, the agent's own sign-in included.
func TestABridgedSessionStartsSessionsOfTheirOwn(t *testing.T) {
	f, bridge := newBridgedFixture(t)
	started := func(args map[string]any) *apppb.Session {
		t.Helper()
		args["prompt"], args["wait_seconds"] = "go", 4
		got := f.call(sidA, "session_create", args)
		p, err := uri.Parse(fmt.Sprint(got["session"]))
		if err != nil {
			t.Fatalf("start %v: %v", args, got)
		}
		return f.session(p.Session.String())
	}
	if s := started(map[string]any{}); s.GetProvider() != pid || s.GetModel() != "net-model" {
		t.Fatalf("unnamed: through %q on %q, not the default", s.GetProvider(), s.GetModel())
	}
	if s := started(map[string]any{"provider": "own"}); s.GetProvider() != "" {
		t.Fatalf("own sign-in: through %q", s.GetProvider())
	}
	if s := started(map[string]any{"provider": "Relay", "model": "net-model"}); s.GetProvider() != pid {
		t.Fatalf("named provider: through %q", s.GetProvider())
	}
	f.must("node.setStart", &apppb.StartSettings{Auto: true, Choices: []*apppb.StartChoice{{Agent: "other", Provider: pid, Model: "net-model"}}})
	if s := started(map[string]any{"agent": "other"}); s.GetProvider() == bridge {
		t.Fatalf("another agent took the starter's bridge: %v", s)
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
	got := one.call(sidA, "session_create", map[string]any{"prompt": "go", "via": map[string]any{"node": "two", "agent": "gate", "provider": "Relay"}, "wait_seconds": 4})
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
		one.send(sidA, fmt.Sprintf(`call session_create {"prompt":"go",%s}`, tc.args))
		one.waitIdle(sidA)
		if said := one.said(sidA); !strings.Contains(said, tc.want) || len(one.rows(sessions)) != before {
			t.Fatalf("%s: %s", tc.args, said)
		}
	}
}
