package app

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// cleanupChainNodes lets B reach both neighbors and observes roster removal.
type cleanupChainNodes struct {
	Nodes
	mu      sync.Mutex
	routes  map[keywire.NodeID]*testNodes
	removed map[keywire.NodeID]bool
}

func (n *cleanupChainNodes) Others() []NodeInfo {
	n.mu.Lock()
	defer n.mu.Unlock()
	var out []NodeInfo
	for id, route := range n.routes {
		if !n.removed[id] {
			out = append(out, route.other)
		}
	}
	return out
}
func (n *cleanupChainNodes) Client(ctx context.Context, id keywire.NodeID) (*state.Client, error) {
	n.mu.Lock()
	route := n.routes[id]
	removed := n.removed[id]
	n.mu.Unlock()
	if route == nil || removed {
		return nil, errors.New("Node removed")
	}
	return route.Client(ctx, id)
}
func (n *cleanupChainNodes) remove(id keywire.NodeID) {
	n.mu.Lock()
	n.removed[id] = true
	n.mu.Unlock()
}

func newNodeChain(t *testing.T, makeNode func(Nodes) *fixture) (a, b, c *fixture, toA, toB *testNodes, members *cleanupChainNodes) {
	ab := newNodePair(t)
	signer := keywire.NewSigner([32]byte{9})
	keys, _ := keywire.GenerateKeypair()
	if err := ab.roster.Grant(ab.s1, keywire.Grant{Kind: keywire.GrantOwnerAdd, Signing: signer.Public(), Noise: keys.Public, Name: "three"}); err != nil {
		t.Fatal(err)
	}
	id, _ := ab.roster.NodeOf(keys.Public)
	bc := &nodePair{t: t, network: ab.network, roster: ab.roster, k1: ab.k2, k2: keys, s1: ab.s2, s2: signer, id1: ab.id2, id2: id}
	fromA, toA := ab.nodes()
	toC, toB := bc.nodes()
	fromA.setDown(true)
	toA.setDown(true)
	toC.setDown(true)
	toB.setDown(true)
	members = &cleanupChainNodes{Nodes: toA, routes: map[keywire.NodeID]*testNodes{toA.other.ID: toA, toC.other.ID: toC}, removed: map[keywire.NodeID]bool{}}
	a, b, c = makeNode(fromA), makeNode(members), makeNode(toB)
	// Stop every app before closing any of the Networks serving its State.
	defer t.Cleanup(func() { a.stop(); b.stop(); c.stop() })
	urls := []string{
		ab.serve(fromA, a.srv, ab.k1, ab.s1),
		ab.serve(toA, b.srv, ab.k2, ab.s2),
		bc.serve(toB, c.srv, keys, signer),
	}
	toA.mu.Lock()
	network := toA.net
	toA.mu.Unlock()
	toC.mu.Lock()
	toC.net = network
	toC.mu.Unlock()
	for i, s := range []keywire.Signer{ab.s1, ab.s2, signer} {
		if err := ab.roster.Grant(s, keywire.Grant{Kind: keywire.GrantNode, Name: "synthetic-node", Endpoints: []string{urls[i]}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []*testNodes{fromA, toA, toC, toB} {
		ab.waitConnected(n)
	}
	return a, b, c, toA, toB, members
}

func newCleanupChain(t *testing.T) (a, b, c *fixture, toA, toB *testNodes, members *cleanupChainNodes) {
	a, b, c, toA, toB, members = newNodeChain(t, func(nodes Nodes) *fixture {
		return newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Nodes = nodes; a.Secrets = t.TempDir() })
	})
	a.must("provider.save", localEndpoint())
	onB := localEndpoint()
	onB.Id = movedPID
	onB.MoveSource = &apppb.ProviderMoveSource{Node: toA.other.ID.String(), Id: pid, Revision: a.providerRevision(pid)}
	b.must("provider.save", onB)
	onC := localEndpoint()
	onC.Id = "ccccccccccccccccccccccccca"
	onC.MoveSource = &apppb.ProviderMoveSource{Node: toB.other.ID.String(), Id: movedPID, Revision: b.providerRevision(movedPID)}
	c.must("provider.save", onC)
	return a, b, c, toA, toB, members
}

func TestProviderCleanupWaitsForItsSourcesCleanup(t *testing.T) {
	for _, removed := range []bool{false, true} {
		name := "source reconnects"
		if removed {
			name = "source removed from Network"
		}
		t.Run(name, func(t *testing.T) {
			a, b, c, toA, toB, members := newCleanupChain(t)
			const finalID = "ccccccccccccccccccccccccca"
			retryB, retryC := map[string]providerCleanupRetry{}, map[string]providerCleanupRetry{}
			now := time.Now()
			if err := b.app.cleanupProviderSources(b.ctx, retryB, now); err != nil {
				t.Fatal(err)
			}
			toB.setDown(false)
			cl, err := toB.Client(c.ctx, toB.other.ID)
			if err != nil {
				t.Fatal(err)
			}
			request := mustMarshal(&apppb.DeleteProvider{Id: movedPID, Expected: b.providerRevision(movedPID)})
			_, err = cl.Query(c.ctx, "provider.cleanup", request)
			var failure *state.Failure
			if !errors.As(err, &failure) || failure.Code != "pending" {
				t.Fatalf("wanted pending cleanup, got %v", err)
			}
			if err := c.app.cleanupProviderSources(c.ctx, retryC, now); err != nil {
				t.Fatal(err)
			}
			if !a.holds(pid) || !b.holds(movedPID) || c.storedProvider(finalID).GetMoveSource() == nil {
				t.Fatal("pending cleanup lost a source or its intent")
			}
			if removed {
				members.remove(toA.other.ID)
				// The receiving end must release the chain without waiting for B's
				// backed-off worker to notice the roster change.
				if _, err := cl.Query(c.ctx, "provider.cleanup", request); err != nil {
					t.Fatal(err)
				}
			} else {
				toA.setDown(false)
				if err := b.app.cleanupProviderSources(b.ctx, retryB, now.Add(cleanupMax)); err != nil {
					t.Fatal(err)
				}
				if a.holds(pid) || b.storedProvider(movedPID).GetMoveSource() != nil {
					t.Fatal("A cleanup did not settle before B cleanup")
				}
			}
			if err := c.app.cleanupProviderSources(c.ctx, retryC, now.Add(cleanupMax)); err != nil {
				t.Fatal(err)
			}
			if b.holds(movedPID) || c.storedProvider(finalID).GetMoveSource() != nil || c.heldKey(finalID) != secret {
				t.Fatal("chain did not settle or lost destination key")
			}
			if !removed && a.holds(pid) {
				t.Fatal("A's leftover copy survived")
			}
		})
	}
}

func TestProviderCleanupDropsRemovedNodeDuringBackoff(t *testing.T) {
	_, b, _, toA, _, members := newCleanupChain(t)
	retries := map[string]providerCleanupRetry{}
	now := time.Now()
	if err := b.app.cleanupProviderSources(b.ctx, retries, now); err != nil {
		t.Fatal(err)
	}
	members.remove(toA.other.ID)
	if err := b.app.cleanupProviderSources(b.ctx, retries, now); err != nil {
		t.Fatal(err)
	}
	if b.storedProvider(movedPID).GetMoveSource() != nil || len(retries) != 0 {
		t.Fatal("removed Node retained pending cleanup during backoff")
	}
}
