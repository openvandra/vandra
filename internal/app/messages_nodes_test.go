package app

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// testNodes implements app.Nodes for one of two Nodes of a test Network,
// reaching the other over a live keywire connection served by the state
// extension.
type testNodes struct {
	network keywire.NetworkID
	self    keywire.NodeID
	roster  *keywire.Roster
	other   NodeInfo
	key     keywire.Key // the other Node's static key

	mu     sync.Mutex
	net    *keywire.Network
	down   bool
	client *state.Client
}

func (n *testNodes) Self() (keywire.NetworkID, keywire.NodeID) { return n.network, n.self }
func (n *testNodes) SelfName() string {
	if o, ok := n.roster.Owner(n.self); ok {
		return o.Name
	}
	return ""
}
func (n *testNodes) Others() []NodeInfo {
	n.mu.Lock()
	other := n.other
	other.Online = !n.down && n.net != nil && n.net.Connected(n.key)
	n.mu.Unlock()
	return []NodeInfo{other}
}
func (*testNodes) Alone() bool           { return false }
func (*testNodes) RosterVersion() uint64 { return 0 }

func (n *testNodes) Client(_ context.Context, node keywire.NodeID) (*state.Client, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.down || node != n.other.ID || n.client == nil {
		return nil, errors.New("unreachable")
	}
	return n.client, nil
}

// setDown makes the other Node unreachable from n, or reachable again.
func (n *testNodes) setDown(down bool) {
	n.mu.Lock()
	n.down = down
	n.mu.Unlock()
}

// nodePair is the shared identity of a two-Node test Network.
type nodePair struct {
	t        *testing.T
	network  keywire.NetworkID
	roster   *keywire.Roster
	k1, k2   keywire.Keypair
	s1, s2   keywire.Signer
	id1, id2 keywire.NodeID
}

// newNodePair opens the Network's roster and admits two owner Nodes.
func newNodePair(t *testing.T) *nodePair {
	t.Helper()
	genesis, other := keywire.NewSigner([32]byte{7}), keywire.NewSigner([32]byte{8})
	network := keywire.GenesisNetwork(genesis.Public(), Domain)
	roster, err := keywire.OpenRoster(network, keywire.MemoryRosterStore(), time.Now, Domain)
	if err != nil {
		t.Fatal(err)
	}
	k1, _ := keywire.GenerateKeypair()
	k2, _ := keywire.GenerateKeypair()
	for _, g := range []keywire.Grant{
		{Kind: keywire.GrantOwnerAdd, Signing: genesis.Public(), Noise: k1.Public, Name: "one"},
		{Kind: keywire.GrantOwnerAdd, Signing: other.Public(), Noise: k2.Public, Name: "two"},
	} {
		if err := roster.Grant(genesis, g); err != nil {
			t.Fatal(err)
		}
	}
	id1, _ := roster.NodeOf(k1.Public)
	id2, _ := roster.NodeOf(k2.Public)
	return &nodePair{t: t, network: network, roster: roster, k1: k1, k2: k2, s1: genesis, s2: other, id1: id1, id2: id2}
}

// nodes makes the two Nodes' app.Nodes, each reaching the other once wired.
func (p *nodePair) nodes() (one, two *testNodes) {
	one = &testNodes{network: p.network, self: p.id1, roster: p.roster, other: NodeInfo{ID: p.id2, Name: "two"}, key: p.k2.Public}
	two = &testNodes{network: p.network, self: p.id2, roster: p.roster, other: NodeInfo{ID: p.id1, Name: "one"}, key: p.k1.Public}
	return one, two
}

// wire stands up each Node's keywire Network over its state, serves it,
// publishes its endpoints, and waits until each reaches the other.
func (p *nodePair) wire(oneNodes, twoNodes *testNodes, oneSrv, twoSrv *state.State) {
	url1 := p.serve(oneNodes, oneSrv, p.k1, p.s1)
	url2 := p.serve(twoNodes, twoSrv, p.k2, p.s2)
	for _, g := range []struct {
		s    keywire.Signer
		name string
		url  string
	}{{p.s1, "one", url1}, {p.s2, "two", url2}} {
		if err := p.roster.Grant(g.s, keywire.Grant{Kind: keywire.GrantNode, Name: g.name, Endpoints: []string{g.url}}); err != nil {
			p.t.Fatal(err)
		}
	}
	p.connect(oneNodes, twoNodes, url2)
}

// serve builds n's Network, carrying srv's extension, on a test server.
func (p *nodePair) serve(n *testNodes, srv *state.State, kp keywire.Keypair, signer keywire.Signer) string {
	net, err := keywire.New(keywire.Config{
		Domain: Domain, App: "vandra", Network: p.network, Keypair: kp, Signer: signer,
		Roster: p.roster, Limits: keywire.DefaultLimits(), Extensions: []keywire.Extension{srv.Extension()},
		Passive: true, // connect dials once per link, even when both ends advertise addresses.
	})
	if err != nil {
		p.t.Fatal(err)
	}
	hs := httptest.NewServer(net)
	p.t.Cleanup(func() { _ = net.Close(); hs.Close() })
	n.mu.Lock()
	n.net = net
	n.mu.Unlock()
	return "ws" + strings.TrimPrefix(hs.URL, "http")
}

// connect gives the pair one bidirectional connection. With both Nodes
// dialing, a connection seen by Connected can already be going away.
// Wait for both ends to select the link before an app can open a stream.
func (p *nodePair) connect(from, to *testNodes, url string) {
	p.t.Helper()
	ctx, cancel := context.WithTimeout(p.t.Context(), 5*time.Second)
	defer cancel()
	if err := from.net.Connect(ctx, url, from.key); err != nil {
		p.t.Fatal(err)
	}
	for _, n := range []*testNodes{from, to} {
		watch, stop := context.WithCancel(ctx)
		ready := false
		n.net.Watch(watch, func(peers []keywire.PeerState) {
			for _, peer := range peers {
				if peer.Peer.Key == n.key {
					ready = true
					stop()
					return
				}
			}
		})
		stop()
		if !ready {
			p.t.Fatalf("no path from %s to %s", n.self, n.other.ID)
		}
	}
	for _, n := range []*testNodes{from, to} {
		cl, err := state.NewClient(state.ForPeer(n.net, n.key), state.ClientOptions{RequestTimeout: time.Second, Limits: Limits()})
		if err != nil {
			p.t.Fatal(err)
		}
		n.mu.Lock()
		n.client = cl
		n.mu.Unlock()
	}
}

// newNodeFixtures runs two Nodes, each with sessions A and B, that reach
// each other.
func newNodeFixtures(t *testing.T, setup ...func(*App)) (one, two *fixture, oneNodes, twoNodes *testNodes) {
	t.Helper()
	pair := newNodePair(t)
	oneNodes, twoNodes = pair.nodes()
	one, _ = newMessagingFixture(t, append([]func(*App){func(a *App) { a.Nodes = oneNodes }}, setup...)...)
	two, _ = newMessagingFixture(t, append([]func(*App){func(a *App) { a.Nodes = twoNodes }}, setup...)...)
	// Register last, even if wiring fails: the apps need their role feeds
	// until Run returns, before the Networks below are closed.
	defer t.Cleanup(func() { one.stop(); two.stop() })
	pair.wire(oneNodes, twoNodes, one.srv, two.srv)
	// A connection can precede plugin registration on either Node.
	waitForSticky(t, one, "one")
	waitForSticky(t, two, "two")
	return one, two, oneNodes, twoNodes
}

func waitForSticky(t *testing.T, f *fixture, side string) {
	t.Helper()
	if f.app.Witness || f.app.inproc["sticky"] == nil {
		t.Fatalf("Node %s must be a non-witness with the sticky router", side)
	}
	sub, err := f.srv.Watch(f.ctx, routersName, nil)
	if err != nil {
		t.Fatalf("Node %s: watching routers: %v", side, err)
	}
	defer func() { _ = sub.Close() }()
	for {
		batch, err := sub.Next(f.ctx)
		if err != nil {
			t.Fatalf("Node %s did not publish sticky: %v", side, err)
		}
		for _, row := range batch.Rows {
			if row.ID == "sticky" && !row.Deleted {
				return
			}
		}
	}
}

func TestNodeFixtureShutdownKeepsNetworksUntilAppsStop(t *testing.T) {
	one, two, oneNodes, twoNodes := newNodeFixtures(t)
	for i, f := range []*fixture{one, two} {
		n := []*testNodes{oneNodes, twoNodes}[i]
		var ctx context.Context
		f.eventually("app starts", func() bool {
			f.app.mu.Lock()
			ctx = f.app.runCtx
			f.app.mu.Unlock()
			return ctx != nil
		})
		f.app.turns.Go(func() {
			<-ctx.Done()
			if !n.net.Connected(n.key) {
				t.Error("Network closed before the app finished stopping")
			}
		})
	}
}

func TestAskReachesASessionOnAnotherNode(t *testing.T) {
	one, two, _, _ := newNodeFixtures(t)
	b := two.app.sessionURI(sidB)
	got := one.call(sidA, "message_send", map[string]any{"reply": true, "to": b, "text": "across?", "wait_seconds": 4})
	if got["status"] != "replied" || !strings.Contains(got["reply"].(string), "across?") {
		t.Fatalf("ask: %v", got)
	}
	target := got["target"].(map[string]any)
	if target["title"] != "title b" || target["node"] != "two" {
		t.Fatalf("target: %v", target)
	}
	two.waitIdle(sidB)
	// The other Node names where it came from by its own roster.
	if seen := two.items(sidB)[0]; !strings.Contains(seen, `node="one"`) || !strings.Contains(seen, `from="`+one.app.sessionURI(sidA)+`"`) {
		t.Fatalf("B saw %v", seen)
	}
}

func TestAMessageWaitsForItsNode(t *testing.T) {
	one, two, oneNodes, _ := newNodeFixtures(t)
	oneNodes.setDown(true)
	got := one.call(sidA, "message_send", map[string]any{"to": two.app.sessionURI(sidB), "text": "later"})
	if got["status"] != "queued" {
		t.Fatalf("send: %v", got)
	}
	oneNodes.setDown(false)
	signal(one.app.outboxPoke)
	deadline := time.Now().Add(4 * time.Second)
	for len(two.items(sidB)) == 0 || !strings.Contains(two.items(sidB)[0], "later") {
		if time.Now().After(deadline) {
			t.Fatalf("B has %v", two.items(sidB))
		}
		time.Sleep(time.Millisecond)
	}
}

func TestANodeDeliversOnlyItsOwnSessionsMessages(t *testing.T) {
	one, two, oneNodes, _ := newNodeFixtures(t)
	// One claims a message sent by a session of Node two.
	forged := two.app.messageURI(sidA, "aaaaaaaaaaaaaaaaaaaaaaaaaa")
	err := one.app.remoteDeliver(one.ctx, oneNodes.other.ID, "aaaaaaaaaaaaaaaaaaaaaaaaaa", mustDeliver(t, forged, two.app.sessionURI(sidA), sidB))
	var rej *state.Rejection
	if !errors.As(err, &rej) || rej.Code != "forbidden" {
		t.Fatalf("forged: %v", err)
	}
	if len(two.items(sidB)) != 0 {
		t.Fatalf("B got %v", two.items(sidB))
	}
}

func mustDeliver(t *testing.T, msg, from, to string) []byte {
	t.Helper()
	b, err := proto.Marshal(&apppb.Deliver{Uri: msg, To: to, Kind: apppb.MessageKind_MESSAGE_KIND_MESSAGE, Text: "forged",
		From: &apppb.MessageParty{Uri: from}})
	if err != nil {
		t.Fatal(err)
	}
	return b
}
