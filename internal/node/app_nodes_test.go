package node

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app"
)

func TestAppNodes(t *testing.T) {
	a, nodes := startNodes(t, shortDir(t))
	joinedDir := shortDir(t)
	out := &syncBuffer{}
	result := make(chan error, 1)
	link := strings.Fields(a.output)[len(strings.Fields(a.output))-1]
	joinCtx := ctx(t)
	go func() {
		result <- Join(joinCtx, JoinConfig{Dir: joinedDir, Name: "Node B", Out: out}, link)
	}()
	var code string
	eventually(t, func() bool {
		for _, line := range strings.Split(out.String(), "\n") {
			if strings.HasPrefix(line, "Code: ") {
				code = strings.TrimSuffix(strings.Fields(line)[1], ".")
				return true
			}
		}
		select {
		case err := <-result:
			t.Fatalf("join before code: %v", err)
		default:
		}
		return false
	})
	answerCode(t, a.dir, code, true)
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx(t).Done():
		t.Fatal("join did not finish")
	}
	b, other := startNodes(t, joinedDir)
	joined, err := loadIdentity(joinedDir)
	if err != nil {
		t.Fatal(err)
	}
	// Nodes do not advertise loopback listeners; publish this test's address.
	if err := nodes.roster.Grant(joined.Signer, keywire.Grant{
		Kind: keywire.GrantNode, Name: "Node B", Endpoints: []string{b.url},
	}); err != nil {
		t.Fatal(err)
	}
	for _, pair := range []struct {
		run   *running
		nodes *appNodes
	}{{a, nodes}, {b, other}} {
		want, ok := pair.nodes.roster.NodeOf(pair.run.key)
		network, self := pair.nodes.Self()
		if !ok || network != pair.run.network || self != want {
			t.Fatalf("Self() = %s, %s; roster node %s, found %v", network, self, want, ok)
		}
	}
	_, target := other.Self()
	if got := nodes.Others(); len(got) != 1 || got[0] != (app.NodeInfo{ID: target, Name: "Node B"}) {
		t.Fatalf("Others() = %+v", got)
	}

	cl, err := nodes.Client(ctx(t), target)
	if err != nil {
		t.Fatal(err)
	}
	// The first request opens a connection to the other Node on demand.
	if _, err := cl.Query(ctx(t), "session.list", nil); err != nil {
		t.Fatal(err)
	}
	if got := nodes.Others(); len(got) != 1 || got[0] != (app.NodeInfo{ID: target, Name: "Node B", Online: true}) {
		t.Fatalf("Others() after connect = %+v", got)
	}
	var failure *state.Failure
	if _, err := cl.CommandResult(ctx(t), [16]byte{2}, "device.invite", nil); !errors.As(err, &failure) || failure.Code != "forbidden" {
		t.Fatalf("private command: %v", err)
	}
	// Only devices name the Network or change how it is joined.
	for i, name := range []string{"network.rename", "node.rename", "admission.configure", "admission.setPassword"} {
		if _, err := cl.CommandResult(ctx(t), [16]byte{byte(i + 3)}, name, nil); !errors.As(err, &failure) || failure.Code != "forbidden" {
			t.Fatalf("Node changed joining settings: %s %v", name, err)
		}
	}
	// One client serves every call to a Node, and outlives any one
	// connection: it opens each request on the best connection of the moment.
	if again, err := nodes.Client(ctx(t), target); err != nil || again != cl {
		t.Fatalf("cached client = %p, %v; want %p", again, err, cl)
	}
	if _, err := nodes.Client(ctx(t), keywire.NodeID{}); err == nil {
		t.Fatal("unknown node accepted")
	}
}

func startNodes(t *testing.T, dir string) (*running, *appNodes) {
	t.Helper()
	ready := make(chan *appNodes, 1)
	n := start(t, dir, func(cfg *Config) {
		cfg.disablePeerDialer = true
		cfg.hooks = &nodeHooks{nodesReady: func(nodes *appNodes) { ready <- nodes }}
	})
	return n, <-ready
}

func TestAppNodesOthersExcludesConflicts(t *testing.T) {
	signer := keywire.NewSigner([32]byte{1})
	id := keywire.GenesisNetwork(signer.Public(), app.Domain)
	roster, err := keywire.OpenRoster(id, keywire.MemoryRosterStore(), time.Now, app.Domain)
	if err != nil {
		t.Fatal(err)
	}
	for i := byte(1); i <= 4; i++ {
		if err := roster.Grant(signer, keywire.Grant{
			Kind: keywire.GrantOwnerAdd, Signing: keywire.NewSigner([32]byte{i}).Public(),
			Noise: keywire.Key{i}, Node: keywire.NodeID{min(i, 3)}, Name: "Node",
		}); err != nil {
			t.Fatal(err)
		}
	}
	nodes := &appNodes{id: id, roster: roster, key: keywire.Key{1}}
	if got := nodes.Others(); len(got) != 1 || got[0] != (app.NodeInfo{ID: keywire.NodeID{2}, Name: "Node"}) {
		t.Fatalf("Others() = %+v", got)
	}
}

// A Node is alone until the roster holds another owner, one in conflict
// included: neither two that claim one id nor the third beside them is.
func TestAppNodesAlone(t *testing.T) {
	signer := keywire.NewSigner([32]byte{1})
	id := keywire.GenesisNetwork(signer.Public(), app.Domain)
	roster, err := keywire.OpenRoster(id, keywire.MemoryRosterStore(), time.Now, app.Domain)
	if err != nil {
		t.Fatal(err)
	}
	alone := func(key byte) bool {
		return (&appNodes{id: id, roster: roster, key: keywire.Key{key}}).Alone()
	}
	add := func(key, node byte) {
		t.Helper()
		if err := roster.Grant(signer, keywire.Grant{
			Kind: keywire.GrantOwnerAdd, Signing: keywire.NewSigner([32]byte{key}).Public(),
			Noise: keywire.Key{key}, Node: keywire.NodeID{node}, Name: "Node",
		}); err != nil {
			t.Fatal(err)
		}
	}
	add(1, 1)
	if !alone(1) {
		t.Fatal("the only Node is not alone")
	}
	if alone(2) {
		t.Fatal("a Node the roster does not hold is alone")
	}
	add(2, 2)
	add(3, 2)
	for key := byte(1); key <= 3; key++ {
		nodes := &appNodes{id: id, roster: roster, key: keywire.Key{key}}
		if key == 1 && len(nodes.Others()) != 0 {
			t.Fatal("the Nodes in conflict are reachable")
		}
		if nodes.Alone() {
			t.Fatalf("Node %d of three is alone", key)
		}
	}
	for _, key := range []byte{2, 3} {
		if err := roster.RemoveOwner(signer, keywire.NewSigner([32]byte{key}).Public()); err != nil {
			t.Fatal(err)
		}
	}
	if !alone(1) {
		t.Fatal("the only Node left is not alone")
	}
}

func TestClientBeforeNetworkReady(t *testing.T) {
	id, err := loadIdentity(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	nodes, stop, err := newAppNodes(id, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	_, self := nodes.Self()
	if client, err := nodes.Client(t.Context(), self); err == nil || client != nil || len(nodes.clients) != 0 {
		t.Fatal("cached a client before the Network was ready")
	}
}

// The version has moved on by the time a roster change returns, stops with
// the watch, and is never missing in silence.
func TestRosterVersionFollowsTheRoster(t *testing.T) {
	id, err := loadIdentity(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	nodes, stop, err := newAppNodes(id, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	other := keywire.NewSigner([32]byte{2}).Public()
	add := keywire.Grant{Kind: keywire.GrantOwnerAdd, Signing: other, Noise: keywire.Key{2}, Name: "Other"}
	before := nodes.RosterVersion()
	if err := id.Roster.Grant(id.Signer, add); err != nil {
		t.Fatal(err)
	}
	added := nodes.RosterVersion()
	if added <= before || len(nodes.Others()) != 1 {
		t.Fatal("an added Node left the version behind", before, added)
	}
	if err := id.Roster.RemoveOwner(id.Signer, other); err != nil {
		t.Fatal(err)
	}
	removed := nodes.RosterVersion()
	if removed <= added || len(nodes.Others()) != 0 {
		t.Fatal("a removed Node left the version behind", added, removed)
	}
	stop()
	if err := id.Roster.Grant(id.Signer, keywire.Grant{Kind: keywire.GrantNetwork, Name: "Renamed"}); err != nil {
		t.Fatal(err)
	}
	if got := nodes.RosterVersion(); got != removed {
		t.Fatal("still watching after stop", removed, got)
	}
	for err = nil; err == nil; {
		_, err = id.Roster.Watch(func() {})
	}
	if _, _, err := newAppNodes(id, nil); err == nil {
		t.Fatal("a roster that cannot be watched was accepted")
	}
}
