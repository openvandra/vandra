package app

import (
	"context"
	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"testing"
	"time"
)

func TestRouterOffersAreAskedOnceAWhile(t *testing.T) {
	one, _, _, twoNodes := newNodeFixtures(t, withBridges(t))
	cut, cancel := context.WithCancel(one.ctx)
	cancel()
	if _, err := one.app.cachedEnginesOf(cut, twoNodes.self); err == nil {
		t.Fatal("a cancelled query answered")
	}
	// What a cut-short query got is not kept as the Node's answer.
	if _, err := one.app.cachedEnginesOf(one.ctx, twoNodes.self); err != nil {
		t.Fatalf("after a cancelled query: %v", err)
	}
	for range 3 {
		if _, err := one.app.cachedEnginesOf(one.ctx, twoNodes.self); err != nil {
			t.Fatal(err)
		}
	}
	if n := one.app.offers.misses; n != 1 {
		t.Fatalf("asked the Node %d times", n)
	}
}

type discoveryKey struct{}
type delayedNodes struct{ Nodes }

func delayDiscovery(a *App) { a.Nodes = delayedNodes{a.Nodes} }
func (n delayedNodes) Client(ctx context.Context, id keywire.NodeID) (*state.Client, error) {
	if delay, ok := ctx.Value(discoveryKey{}).(func()); ok {
		delay()
	}
	return n.Nodes.Client(ctx, id)
}

func TestRouterCachesDiscoveryTimeout(t *testing.T) {
	one, _, _, two := newNodeFixtures(t, delayDiscovery)
	ctx, cancel := context.WithTimeout(one.ctx, time.Millisecond)
	defer cancel()
	<-ctx.Done()
	if _, err := one.app.cachedEnginesOf(ctx, two.self); err == nil {
		t.Fatal("expired request succeeded")
	}
	if _, err := one.app.cachedEnginesOf(one.ctx, two.self); err == nil {
		t.Fatal("immediate retry reached the Node")
	}
	cache := &one.app.offers
	cache.mu.Lock()
	entry := cache.of[two.self]
	entry.at = time.Now().Add(-candidatesFailed)
	cache.of[two.self] = entry
	cache.mu.Unlock()
	if _, err := one.app.cachedEnginesOf(one.ctx, two.self); err != nil {
		t.Fatal("negative entry never expired", err)
	}
}
