package app

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/router"
)

// Done is evaluated when the Stop handler has joined the flight and
// selects between its completion and this caller's cancellation.
type stopWaiter struct {
	context.Context
	once   sync.Once
	joined chan struct{}
}

func (w *stopWaiter) Done() <-chan struct{} {
	w.once.Do(func() { close(w.joined) })
	return w.Context.Done()
}

func TestRouterSharedRefreshSurvivesFirstStopCancellation(t *testing.T) {
	startsProcesses(t)
	b, home, c, toB, _, members := newNodeChain(t, func(nodes Nodes) *fixture {
		f, _ := newMessagingFixture(t, withBridges(t), func(a *App) { a.Nodes = nodes }, delayDiscovery)
		return f
	})
	_, id := b.app.self()
	_, saved := c.app.self()
	toB.setDown(false)
	members.routes[saved].setDown(false)
	pid, _ := bridgeTo(t, home, saved, "gate", "")
	pick := home.storedProvider(pid)
	// Keep the real Network but exclude maintenance from this interleaving.
	home.stop()
	a := home.app
	listing, err := a.enginesOf(home.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	a.offers.remember(id, cachedOffer{at: time.Now().Add(-candidatesFresh), engines: listing})
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	run := context.WithValue(home.ctx, discoveryKey{}, func(ctx context.Context) {
		if calls.Add(1) == 1 {
			close(started)
		}
		select {
		case <-release:
		case <-ctx.Done():
			t.Errorf("shared discovery ended early: %v", ctx.Err())
		}
	})
	a.runCtx = run
	defer a.turns.Wait()
	x, cancel := context.WithCancel(run)
	defer cancel()
	y := &stopWaiter{Context: home.ctx, joined: make(chan struct{})}
	stop := &apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Stop{Stop: &apppb.BridgeStop{}}}
	deliver := func(ctx context.Context, sid string) <-chan struct{} {
		done := make(chan struct{})
		use := a.usedBridge(sid, id.String(), "gate", id)
		go func() {
			defer close(done)
			defer a.finishBridge(use, id)
			err := a.deliverBridgeStop(ctx, sid, use, id, stop, func(*apppb.BridgeEvent) error {
				if sid == sidB {
					checkLiveOffer(t, a, id)
				}
				return ctx.Err()
			})
			if err != ctx.Err() || (sid == sidA && err != context.Canceled) {
				t.Errorf("unexpected delivery error: %v", err)
			}
		}()
		return done
	}
	await := func(ch <-chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case <-home.ctx.Done():
			t.Fatal(home.ctx.Err())
		}
	}
	first := deliver(x, sidA)
	await(started)
	second := deliver(y, sidB)
	await(y.joined)
	cancel()
	await(first)
	select {
	case <-second:
		t.Fatal("second Stop escaped before discovery")
	default:
	}
	close(release)
	await(second)
	a.offers.mu.Lock()
	left := len(a.offers.refreshing)
	a.offers.mu.Unlock()
	if calls.Load() != 1 || left != 0 {
		t.Fatal("discovery duplicated or slot retained")
	}
	a.mu.Lock()
	xAnswered, yAnswered := a.bridgeUsers[sidA].answered, a.bridgeUsers[sidB].answered
	a.mu.Unlock()
	if xAnswered == id || yAnswered != id {
		t.Fatal("wrong successful session")
	}
	previous := &apppb.TurnVia{Node: id.String(), Agent: "gate"}
	candidates, choices := a.routerCandidates(home.ctx, pick, "", previous)
	d := router.Sticky(router.RouteRequest{Candidates: candidates, Pick: candidateOf(pick, "").ID, Previous: viaCandidate(previous)})
	chosen := choices[d.Candidate]
	if chosen == nil || chosen.provider.Node != id.String() {
		t.Fatal("immediate follow-up lost B")
	}
	served := &b.app.agent("gate").(*caller).served
	before := served.Load()
	in := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{{Kind: &apppb.BridgeItem_User{User: "follow up"}}}}
	stopped := false
	send := func(e *apppb.BridgeEvent) error { stopped = e.GetStop() != nil; return nil }
	if err := a.answerBridgeTarget(home.ctx, chosen.provider, sidB, in, send, send); err != nil || !stopped || served.Load() != before+1 {
		t.Fatalf("B did not serve the follow-up: %v", err)
	}
}

func TestRouterFreshStopDoesNotWaitAndShutdownCancelsRefresh(t *testing.T) {
	one, _, _, remote := newNodeFixtures(t, withBridges(t), delayDiscovery)
	a := one.app
	id := remote.self
	started := make(chan struct{})
	ended := make(chan error, 1)
	one.eventually("running Node", func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.runCtx == nil {
			return false
		}
		a.runCtx = context.WithValue(a.runCtx, discoveryKey{}, func(ctx context.Context) {
			close(started)
			<-ctx.Done()
			ended <- ctx.Err()
		})
		return true
	})
	// Block discovery while a listing still has about three seconds left.
	old := cachedOffer{at: time.Now().Add(-2 * time.Second), engines: &apppb.Engines{}}
	a.offers.remember(id, old)
	use := a.usedBridge(sidA, id.String(), "gate", id)
	defer a.finishBridge(use, id)
	stop := &apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Stop{Stop: &apppb.BridgeStop{}}}
	begin := time.Now()
	var delivered time.Duration
	err := a.deliverBridgeStop(one.ctx, sidA, use, id, stop, func(*apppb.BridgeEvent) error {
		delivered = time.Since(begin)
		return nil
	})
	if err != nil || delivered >= routerOfferTimeout/2 {
		t.Fatalf("Stop delayed by discovery: %v, %v", delivered, err)
	}
	select {
	case <-started:
	case <-one.ctx.Done():
		t.Fatal("no asynchronous renewal")
	}
	one.stop()
	if err := <-ended; err != context.Canceled {
		t.Fatalf("discovery outlived shutdown: %v", err)
	}
	if len(a.offers.refreshing) != 0 || a.offers.of[id] != old {
		t.Fatal("shutdown retained discovery or replaced the valid listing")
	}
}
