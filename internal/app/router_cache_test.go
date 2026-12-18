package app

import (
	"context"
	"testing"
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
