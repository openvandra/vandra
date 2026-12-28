package app

import (
	"bytes"
	"errors"
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	relay       = "relayaaaaaaaaaaaaaaaaaaaaa"
	account     = "accountaaaaaaaaaaaaaaaaaaa"
	onward      = "onwardaaaaaaaaaaaaaaaaaaaa"
	relaySecret = "sk-relay-00000000000000000000"
	tokenSecret = "sk-ant-oat-000000000000000000"
)

// withPlain offers, besides the gate, an agent that answers no bridges.
func withPlain(t *testing.T) func(*App) {
	return func(a *App) {
		g := &gate{dir: t.TempDir(), started: make(chan string, 1), release: make(chan error, 1)}
		a.gens.register(Offered{ID: "plain", Name: "Plain", Agent: g}, "")
	}
}

// bridgeNodes runs two Nodes; two has an endpoint the gate can use, a
// Claude account it cannot, and a bridge of its own.
func bridgeNodes(t *testing.T) (one, two *fixture, oneNodes, twoNodes *testNodes) {
	one, two, oneNodes, twoNodes = newNodeFixtures(t, withBridges(t), withPlain(t))
	two.must("provider.save", &apppb.SaveProvider{Id: relay, Name: "Relay", Kind: apppb.ProviderKind_PROVIDER_KIND_ENDPOINT,
		Target: manualTarget("https://relay.example", apppb.BaseMode_BASE_MODE_CHECKED), Dialects: []string{"anthropic.messages"},
		ModelMode: apppb.ProviderModelMode_PROVIDER_MODEL_MODE_PICKED,
		Models:    map[string]*apppb.ModelIds{"anthropic.messages": {Ids: []string{"m-2", "m-1"}}}, Secret: relaySecret})
	two.must("provider.save", &apppb.SaveProvider{Id: account, Name: "Account", Kind: apppb.ProviderKind_PROVIDER_KIND_ACCOUNT, Secret: tokenSecret})
	two.must("provider.save", &apppb.SaveProvider{Id: onward, Name: "Onward", Kind: apppb.ProviderKind_PROVIDER_KIND_BRIDGE, Node: oneNodes.self.String(), Engine: "gate"})
	return one, two, oneNodes, twoNodes
}

// bridgeTo has one keep a bridge to agent on two with provider, and
// returns it and its key.
func bridgeTo(t *testing.T, one *fixture, node keywire.NodeID, agent, provider string) (string, string) {
	t.Helper()
	id, err := one.app.openBridge(one.ctx, &apppb.OpenBridge{Node: node.String(), Engine: agent, EngineProvider: provider})
	if err != nil {
		t.Fatal(err)
	}
	return id, one.bridgeKey(id)
}

func TestBridgesReachEveryEngineOfTheNetwork(t *testing.T) {
	one, _, oneNodes, twoNodes := bridgeNodes(t)
	from := "served " + oneNodes.self.String()

	// The agent's own sign-in, with nothing more asked of two.
	id, key := bridgeTo(t, one, twoNodes.self, "gate", "")
	if status, body := one.ask(id, key, "own"); status != 200 || !strings.Contains(body, from+": own") {
		t.Fatalf("own sign-in: %d %s", status, body)
	}
	// A provider of two's the agent can use, its secret read on two.
	id, key = bridgeTo(t, one, twoNodes.self, "gate", relay)
	want := from + " with " + relay + ":https://relay.example:" + relaySecret + ": across"
	if status, body := one.ask(id, key, "across"); status != 200 || !strings.Contains(body, want) {
		t.Fatalf("usable provider: %d %s", status, body)
	}
	// This Node's own agent too.
	id, key = bridgeTo(t, one, oneNodes.self, "gate", "")
	if status, body := one.ask(id, key, "here"); status != 200 || !strings.Contains(body, from+": here") {
		t.Fatalf("this Node: %d %s", status, body)
	}
}

func TestBridgesRefuseWhatNoEngineAnswers(t *testing.T) {
	one, two, oneNodes, twoNodes := bridgeNodes(t)
	for _, c := range []struct{ name, agent, provider string }{
		{"a bridge on to another bridge", "gate", onward},
		{"a provider the agent cannot use", "gate", account},
		{"a provider that is gone", "gate", "missingaaaaaaaaaaaaaaaaaaa"},
		{"an agent that is not there", "nobody", ""},
		{"an agent that answers no bridges", "plain", ""},
	} {
		id, key := bridgeTo(t, one, twoNodes.self, c.agent, c.provider)
		if status, body := one.ask(id, key, "hello"); status != http.StatusForbidden || strings.Contains(body, "served") {
			t.Errorf("%s: %d %s", c.name, status, body)
		}
	}
	// No more on this Node's own agents.
	one.must("provider.save", &apppb.SaveProvider{Id: onward, Name: "Back", Kind: apppb.ProviderKind_PROVIDER_KIND_BRIDGE, Node: twoNodes.self.String(), Engine: "gate"})
	id, key := bridgeTo(t, one, oneNodes.self, "gate", onward)
	if status, body := one.ask(id, key, "loop"); status != http.StatusForbidden || strings.Contains(body, "served") {
		t.Fatalf("a bridge here on to a bridge: %d %s", status, body)
	}
	// Nor a Node no longer of the Network, unlike one out of reach for now.
	const gone = "goneaaaaaaaaaaaaaaaaaaaaaa"
	one.must("provider.save", &apppb.SaveProvider{Id: gone, Name: "Gone", Kind: apppb.ProviderKind_PROVIDER_KIND_BRIDGE, Node: keywire.NodeID{6}.String(), Engine: "gate"})
	if status, body := one.ask(gone, one.bridgeKey(gone), "gone"); status != http.StatusForbidden || strings.Contains(body, "served") {
		t.Fatalf("a Node gone from the Network: %d %s", status, body)
	}
	// A provider deleted answers no more.
	id, key = bridgeTo(t, one, twoNodes.self, "gate", relay)
	two.must("provider.delete", &apppb.DeleteProvider{Id: relay, Expected: two.providerRevision(relay)})
	if status, _ := one.ask(id, key, "again"); status != http.StatusForbidden {
		t.Fatalf("deleted provider: %d", status)
	}
}

func TestBridgesAnswerOnlyTheNetworksNodes(t *testing.T) {
	_, two, oneNodes, _ := bridgeNodes(t)
	open, _ := proto.Marshal(&apppb.EngineOpen{Agent: "gate"})
	for name, peer := range map[string]keywire.Peer{
		"a guest of another Network": {Role: keywire.RoleGuest, Key: keywire.Key{7}, Guest: &keywire.GuestPeer{Network: keywire.NetworkID{9}, Share: [16]byte{1}}},
		"a device, not a Node":       {Role: keywire.RoleMember, Key: keywire.Key{5}},
		"a Node the roster lacks":    {Role: keywire.RoleOwner, Key: keywire.Key{6}, Node: keywire.NodeID{6}},
		"a Node with no id":          {Role: keywire.RoleOwner, Key: keywire.Key{6}},
	} {
		var r *state.Rejection
		if err := two.app.serveRemoteBridge(two.ctx, peer, open, nil); !errors.As(err, &r) || r.Code != "forbidden" {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Another Node of the Network lists its engines, which it may bridge
	// to, but does not make its bridges.
	c, err := oneNodes.Client(two.ctx, oneNodes.other.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Query(two.ctx, enginesQuery, nil); err != nil {
		t.Errorf("a Node listed no engines: %v", err)
	}
	if _, err := c.Query(two.ctx, openQuery, nil); err == nil {
		t.Errorf("a Node asked %s", openQuery)
	}
}

func TestEnginesListUsableProvidersWithoutSecrets(t *testing.T) {
	_, two, _, _ := bridgeNodes(t)
	b, err := (engineLister{two.app}).Query(two.ctx, keywire.Peer{Role: keywire.RoleMember}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{relaySecret, tokenSecret, two.bridgeKey(onward)} {
		if bytes.Contains(b, []byte(secret)) {
			t.Fatal("the list shows a secret")
		}
	}
	got := &apppb.Engines{}
	if err := proto.Unmarshal(b, got); err != nil {
		t.Fatal(err)
	}
	// The plain agent answers none; the gate neither a bridge nor an
	// account it cannot use.
	if len(got.GetEngines()) != 1 || got.GetEngines()[0].GetAgent() != "gate" || got.GetEngines()[0].GetName() != "Gate" {
		t.Fatalf("engines %v", got)
	}
	ps := got.GetEngines()[0].GetProviders()
	if len(ps) != 1 || ps[0].GetId() != relay || ps[0].GetName() != "Relay" || strings.Join(ps[0].GetModels(), ",") != "m-2,m-1" {
		t.Fatalf("providers %v", ps)
	}
}

func TestBridgeKeepsOneBridgePerEngine(t *testing.T) {
	one, _, oneNodes, twoNodes := bridgeNodes(t)
	own, _ := bridgeTo(t, one, twoNodes.self, "gate", "")
	viaRelay, _ := bridgeTo(t, one, twoNodes.self, "gate", relay)
	again, _ := bridgeTo(t, one, twoNodes.self, "gate", "")
	here, _ := bridgeTo(t, one, oneNodes.self, "gate", "")
	if own != again || own == viaRelay || own == here {
		t.Fatalf("bridges %s %s %s %s", own, viaRelay, again, here)
	}
	bridges := 0
	for _, b := range one.rows(providers) {
		p := &apppb.Provider{}
		if proto.Unmarshal(b, p) == nil && p.GetKind() == apppb.ProviderKind_PROVIDER_KIND_BRIDGE {
			bridges++
		}
	}
	if bridges != 3 {
		t.Fatalf("%d bridges kept", bridges)
	}
	for _, m := range []*apppb.OpenBridge{
		{Node: keywire.NodeID{6}.String(), Engine: "gate"},
		{Node: "not-a-node", Engine: "gate"},
		{Node: twoNodes.self.String(), Engine: "../gate"},
		{Node: twoNodes.self.String(), Engine: "gate", EngineProvider: "../secrets"},
	} {
		var r *state.Rejection
		if _, err := one.app.openBridge(one.ctx, m); !errors.As(err, &r) || r.Code != "invalid" {
			t.Errorf("bridge %v: %v", m, err)
		}
	}
}

func TestBridgeOpensWhateverTheLengthOfItsName(t *testing.T) {
	one, _, _, twoNodes := bridgeNodes(t)
	// 71 bytes, the 64th inside the second "·".
	long := "lab-machine · Claude Code · Claude (Ultra, long account name · work)"
	id, err := one.app.openBridge(one.ctx, &apppb.OpenBridge{Node: twoNodes.self.String(), Engine: "gate", EngineProvider: relay, Name: long})
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range one.rows(providers) {
		p := &apppb.Provider{}
		if proto.Unmarshal(b, p) == nil && p.GetId() == id {
			if name := p.GetName(); len(name) > maxProviderName || !utf8.ValidString(name) || !strings.HasPrefix(long, name) {
				t.Fatalf("named %q", name)
			}
			return
		}
	}
	t.Fatal("no bridge kept")
}

func TestEnginesOfferNoOwnSignInThatCannotAnswer(t *testing.T) {
	_, two, _, _ := bridgeNodes(t)
	two.app.mu.Lock()
	two.app.models["gate"] = []*apppb.Model{{Id: "own-model", Name: "Own Model"}}
	two.app.mu.Unlock()
	if err := two.app.publishAgents(two.ctx); err != nil {
		t.Fatal(err)
	}
	gate := func() *apppb.Engine {
		t.Helper()
		for _, e := range two.app.engines(two.ctx).GetEngines() {
			if e.GetAgent() == "gate" {
				return e
			}
		}
		return nil
	}
	if e := gate(); len(e.GetModels()) == 0 || len(e.GetCatalog()) != 1 || e.GetCatalog()[0].GetName() != "Own Model" {
		t.Fatalf("signed in, no own models: %v", e)
	}

	// Signed out, its providers still answer, its own sign-in not.
	if err := two.srv.Update(two.ctx, func(tx state.Tx) error {
		return saveState(tx, "gate", apppb.AgentState_AGENT_STATE_SIGNED_OUT, "")
	}); err != nil {
		t.Fatal(err)
	}
	if e := gate(); e == nil || len(e.GetModels()) != 0 || len(e.GetProviders()) != 1 || len(e.GetCatalog()) != 1 || e.GetCatalog()[0].GetName() != "Own Model" {
		t.Fatalf("signed out: %v", e)
	}

	// With nothing left to answer with, it is not offered at all.
	two.must("provider.delete", &apppb.DeleteProvider{Id: relay, Expected: two.providerRevision(relay)})
	if e := gate(); e != nil {
		t.Fatalf("signed out, no provider: %v", e)
	}

	// Nor while its account refuses bridged turns, signed in again.
	two.must("provider.save", &apppb.SaveProvider{Id: relay, Name: "Relay", Kind: apppb.ProviderKind_PROVIDER_KIND_ENDPOINT,
		Target: manualTarget("https://relay.example", apppb.BaseMode_BASE_MODE_CHECKED), Dialects: []string{"anthropic.messages"}, Secret: relaySecret})
	if err := two.srv.Update(two.ctx, func(tx state.Tx) error {
		return saveState(tx, "gate", apppb.AgentState_AGENT_STATE_READY, "")
	}); err != nil {
		t.Fatal(err)
	}
	two.restrict(apppb.AgentUse_AGENT_USE_PERSON)
	if e := gate(); e != nil {
		t.Fatalf("restricted: %v", e)
	}
}
