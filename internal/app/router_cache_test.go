package app

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
)

type discoveryKey struct{}
type delayedNodes struct {
	Nodes
	onList atomic.Pointer[func()]
}

func delayDiscovery(a *App) { a.Nodes = &delayedNodes{Nodes: a.Nodes} }
func (n *delayedNodes) Others() []NodeInfo {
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

func warmOffer(f *fixture, node keywire.NodeID) {
	f.eventually("remote offer", func() bool { _, err := f.app.cachedEnginesOf(f.ctx, node); return err == nil })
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
		warmOffer(one, two.self)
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
	warmOffer(one, two.self)
}
