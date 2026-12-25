package app

import (
	"context"
	"errors"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestRouterUnsuccessfulAnswerDropsTemporaryTarget(t *testing.T) {
	one, _, _, remote := newNodeFixtures(t, withBridges(t))
	a := one.app
	p := &apppb.Provider{Node: remote.self.String(), Engine: "gate"}
	for _, mode := range []string{"refused", "delivery", "cancel", "release"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(one.ctx)
			defer cancel()
			in := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{{Kind: &apppb.BridgeItem_User{User: mode}}}}
			seen := false
			failed := errors.New("downstream closed")
			send := func(e *apppb.BridgeEvent) error {
				if mode == "refused" {
					seen = e.GetError().GetKind() == apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_REFUSED
				} else if e.GetStop() != nil {
					seen = true
					switch mode {
					case "delivery":
						return failed
					case "cancel":
						cancel()
					case "release":
						a.releaseBridges(sidA, false)
					}
				}
				return nil
			}
			target := p
			if mode == "refused" {
				missing := remote.self
				missing[0] ^= 1
				target = &apppb.Provider{Node: missing.String(), Engine: "gate"}
			}
			err := a.answerBridgeTarget(ctx, target, sidA, in, send, send)
			if !seen || (mode == "delivery" && !errors.Is(err, failed)) {
				t.Fatalf("expected terminal event, seen=%v err=%v", seen, err)
			}
			a.mu.Lock()
			defer a.mu.Unlock()
			use := a.bridgeUsers[sidA]
			if use != nil && (mode == "release" || len(use.pending) != 0 || use.answered != (keywire.NodeID{})) {
				t.Fatal("unsuccessful answer retained a refresh target")
			}
		})
	}
}

func TestRouterAnswerRefreshBounds(t *testing.T) {
	one, _, _, remote := newNodeFixtures(t, withBridges(t), delayDiscovery)
	one.stop()
	a := one.app
	// Supply a live discovery lifetime without the periodic maintenance pass.
	a.runCtx = context.WithValue(one.ctx, discoveryKey{}, func(call context.Context) { <-call.Done() })
	id := remote.self
	use := a.usedBridge(sidA, id.String(), "gate", id)
	other := a.usedBridge(sidA, id.String(), "gate", id)
	a.finishBridge(other, id)
	if use.pending[id] != 1 {
		t.Fatal("finishing one call removed another")
	}
	defer a.finishBridge(use, id)
	old := cachedOffer{at: time.Now().Add(-candidatesFresh), engines: &apppb.Engines{}}
	a.offers.remember(id, old)
	// A saturated refresh pool cannot admit an extra Stop-time query.
	a.offers.refreshing = make(map[keywire.NodeID]chan struct{})
	for i := range maxCachedNodes {
		key := id
		key[0] ^= byte(i)
		key[1] ^= 1
		a.offers.refreshing[key] = make(chan struct{})
	}
	a.renewAnswerOffer(one.ctx, sidA, use, id)
	a.turns.Wait()
	if !a.offers.of[id].at.Equal(old.at) {
		t.Fatal("renewal bypassed the refresh limit")
	}
	clear(a.offers.refreshing)
	a.renewAnswerOffer(one.ctx, sidA, use, id)
	a.turns.Wait()
	if o := a.offers.of[id]; o.err != context.DeadlineExceeded || len(a.offers.refreshing) != 0 {
		t.Fatalf("timed out renewal kept a slot or stale listing: %v", o.err)
	}
}
