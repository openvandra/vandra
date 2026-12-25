package app

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

// Drive the maintenance pass explicitly so the periodic ticker cannot
// consume the miss before the two requests are interleaved.
func refreshFixture(t *testing.T) (*fixture, *testNodes, *testNodes) {
	t.Helper()
	one, _, local, remote := newNodeFixtures(t, withBridges(t), delayDiscovery)
	one.stop()
	one.must("provider.save", &apppb.SaveProvider{Id: pid, Name: "Remote", Kind: apppb.ProviderKind_PROVIDER_KIND_BRIDGE, Node: remote.self.String(), Engine: "gate"})
	return one, local, remote
}

func TestRouterRefreshSharesMissAndKeepsLaterOpen(t *testing.T) {
	for _, first := range []string{"maintenance", "turn"} {
		t.Run(first, func(t *testing.T) {
			one, local, remote := refreshFixture(t)
			a := one.app
			started, release := make(chan struct{}), make(chan struct{})
			var calls atomic.Int32
			var expired atomic.Bool
			ctx := context.WithValue(one.ctx, discoveryKey{}, func(ctx context.Context) {
				if calls.Add(1) == 1 {
					close(started)
				}
				select {
				case <-release:
				case <-ctx.Done():
					expired.Store(true)
				}
			})
			miss := func() {
				if _, err := a.cachedEnginesOf(ctx, remote.self); err != errOfferPending {
					t.Fatalf("turn waited for discovery: %v", err)
				}
			}
			if first == "maintenance" {
				a.refreshBridges(ctx)
			} else {
				miss()
			}
			select {
			case <-started:
			case <-one.ctx.Done():
				t.Fatal("refresh never started")
			}
			if first == "maintenance" {
				miss()
			} else {
				a.refreshBridges(ctx)
			}
			// A direct open has its own verified listing. The earlier refresh
			// then loses its connection and must not replace that listing.
			id, err := a.openBridge(one.ctx, &apppb.OpenBridge{Node: remote.self.String(), Engine: "gate"})
			local.setDown(true)
			defer local.setDown(false)
			close(release)
			a.turns.Wait()
			if err != nil || id != pid {
				t.Fatal(id, err)
			}
			if expired.Load() {
				t.Fatal("refresh expired before the newer listing arrived")
			}
			if n := calls.Load(); n != 1 {
				t.Fatalf("duplicate discoveries: %d", n)
			}
			listing, err := a.cachedEnginesOf(one.ctx, remote.self)
			if err != nil || len(listing.GetEngines()) == 0 {
				t.Fatalf("new listing lost: %v %v", listing, err)
			}
		})
	}
}

func TestRouterCancelledMaintenanceReleasesMiss(t *testing.T) {
	one, _, remote := refreshFixture(t)
	a := one.app
	started := make(chan struct{})
	finished := make(chan error, 1)
	ctx, cancel := context.WithCancel(one.ctx)
	defer cancel()
	ctx = context.WithValue(ctx, discoveryKey{}, func(call context.Context) {
		close(started)
		<-call.Done()
		finished <- call.Err()
	})
	a.refreshBridges(ctx)
	select {
	case <-started:
	case <-one.ctx.Done():
		t.Fatal("refresh never started")
	}
	cancel()
	a.turns.Wait()
	if err := <-finished; err != context.Canceled {
		t.Fatalf("refresh outlived cancellation: %v", err)
	}
	if _, err := a.cachedEnginesOf(one.ctx, remote.self); err != errOfferPending {
		t.Fatalf("cancelled result cached: %v", err)
	}
	a.turns.Wait()
	if listing, err := a.cachedEnginesOf(one.ctx, remote.self); err != nil || len(listing.GetEngines()) == 0 {
		t.Fatalf("retry after cancellation: %v %v", listing, err)
	}
}
