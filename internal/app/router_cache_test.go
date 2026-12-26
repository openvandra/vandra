package app

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/router"
)

type discoveryKey struct{}
type delayedNodes struct {
	Nodes
	onList      atomic.Pointer[func()]
	listBlocked atomic.Pointer[chan struct{}]
}

func delayDiscovery(a *App) { a.Nodes = &delayedNodes{Nodes: a.Nodes} }
func (n *delayedNodes) Others() []NodeInfo {
	if release := n.listBlocked.Load(); release != nil {
		select {
		case <-*release:
		case <-time.After(2 * time.Second):
		}
	}
	if f := n.onList.Swap(nil); f != nil {
		(*f)()
	}
	return n.Nodes.Others()
}
func (n *delayedNodes) Client(ctx context.Context, id keywire.NodeID) (*state.Client, error) {
	if delay, ok := ctx.Value(discoveryKey{}).(func(context.Context)); ok {
		delay(ctx)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return n.Nodes.Client(ctx, id)
}

func awaitOffer(f *fixture, node keywire.NodeID) {
	c := &f.app.offers
	f.eventually("remote offer", func() bool {
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.of[node].engines != nil && c.refreshing[node] == nil
	})
}

func TestRouterColdAndExpiredOffersNeverBlock(t *testing.T) {
	one, _, _, two := newNodeFixtures(t, withBridges(t), delayDiscovery)
	pick := &apppb.Provider{Node: two.self.String(), Engine: "gate"}
	cache := &one.app.offers
	for range 2 {
		var calls atomic.Int32
		release := make(chan struct{})
		ctx := context.WithValue(one.ctx, discoveryKey{}, func(ctx context.Context) {
			calls.Add(1)
			select {
			case <-release:
			case <-ctx.Done():
			}
		})
		short, cancel := context.WithTimeout(ctx, time.Millisecond)
		<-short.Done()
		_, _ = one.app.cachedEnginesOf(short, two.self)
		cancel()
		var wg sync.WaitGroup
		for range 12 {
			wg.Go(func() { _, _ = one.app.cachedEnginesOf(ctx, two.self) })
		}
		wg.Wait()
		start := time.Now()
		candidates, _ := one.app.routerCandidates(ctx, pick, "", nil)
		elapsed := time.Since(start)
		close(release)
		if elapsed > 100*time.Millisecond || len(candidates) == 0 || candidates[0].Reachable == nil || *candidates[0].Reachable {
			t.Fatalf("cold pick after %v: %v", elapsed, candidates)
		}
		awaitOffer(one, two.self)
		if calls.Load() != 1 {
			t.Fatalf("refreshes: %d", calls.Load())
		}
		cache.mu.Lock()
		o := cache.of[two.self]
		o.at = time.Now().Add(-candidatesFresh)
		cache.of[two.self] = o
		cache.mu.Unlock()
	}
}

func TestRouterCachesDiscoveryTimeout(t *testing.T) {
	one, _, _, two := newNodeFixtures(t, delayDiscovery)
	ctx := context.WithValue(one.ctx, discoveryKey{}, func(ctx context.Context) { <-ctx.Done() })
	_, _ = one.app.cachedEnginesOf(ctx, two.self)
	c := &one.app.offers
	one.eventually("discovery timeout", func() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.of[two.self].err == context.DeadlineExceeded })
	if _, err := one.app.cachedEnginesOf(one.ctx, two.self); err != context.DeadlineExceeded {
		t.Fatal(err)
	}
	c.mu.Lock()
	o := c.of[two.self]
	o.at = time.Now().Add(-candidatesFailed)
	c.of[two.self] = o
	c.mu.Unlock()
	_, _ = one.app.cachedEnginesOf(one.ctx, two.self)
	awaitOffer(one, two.self)
}

func TestRouterStickyKeepsIdleBridgeUntilItGoesOffline(t *testing.T) {
	// The default fixture lifetime ends at the first listing expiry.
	startsProcesses(t)
	one, _, local, remote := newNodeFixtures(t, withBridges(t))
	bridgeTo(t, one, remote.self, "gate", "")
	pick := &apppb.Provider{Node: local.self.String(), Engine: "gate"}
	previous := &apppb.TurnVia{Node: remote.self.String(), Agent: "gate"}
	choose := func() string {
		if err := one.ctx.Err(); err != nil {
			t.Fatal(err)
		}
		candidates, choices := one.app.routerCandidates(one.ctx, pick, "", previous)
		decision := router.Sticky(router.RouteRequest{Candidates: candidates, Pick: candidateOf(pick, "").ID, Previous: viaCandidate(previous)})
		selected := choices[decision.Candidate]
		if selected == nil {
			t.Fatal("no upstream")
		}
		return selected.provider.Node
	}
	// No decisions or cache reads until the original listing has expired.
	time.Sleep(candidatesFresh + 100*time.Millisecond)
	if got := choose(); got != remote.self.String() {
		t.Fatalf("healthy idle bridge lost to %s", got)
	}
	local.setDown(true)
	defer local.setDown(false)
	one.eventually("failed background refresh", func() bool {
		c := &one.app.offers
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.of[remote.self].err != nil
	})
	if got := choose(); got != local.self.String() {
		t.Fatalf("offline bridge retained: %s", got)
	}
}
