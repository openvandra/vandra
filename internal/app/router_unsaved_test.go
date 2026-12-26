package app

import (
	"context"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/router"
	"google.golang.org/protobuf/proto"
)

// Prefer a discovered remote engine over the stored pick once advertised.
type alternateRouter struct{ self string }

func (alternateRouter) Info() router.RouterInfo {
	return router.RouterInfo{ID: "alternate", Name: "Alternate"}
}
func (alternateRouter) Close() {}
func (r alternateRouter) Decide(_ context.Context, q router.RouteRequest) (router.RouteDecision, error) {
	for _, c := range q.Candidates {
		if c.Node != r.self && c.ID != q.Pick && c.Agent == "gate" && c.Model == "" && c.Provider == "" && c.Reachable != nil && *c.Reachable {
			return router.RouteDecision{Candidate: c.ID}, nil
		}
	}
	return router.RouteDecision{Candidate: q.Pick}, nil
}

func TestRouterStickyRetainsUnsavedAnsweringNode(t *testing.T) {
	for _, scenario := range []string{"idle", "long", "expiring"} {
		t.Run(scenario, func(t *testing.T) { checkUnsavedAnswer(t, scenario) })
	}
}

func checkUnsavedAnswer(t *testing.T, scenario string) {
	startsProcesses(t)
	// A is the middle of the chain. It can dispatch to B and C.
	b, a, c, toB, _, members := newNodeChain(t, func(nodes Nodes) *fixture {
		f, _ := newMessagingFixture(t, withBridges(t), func(app *App) {
			app.Nodes = nodes
			_, self := nodes.Self()
			app.Routers = map[string]router.Router{"alternate": alternateRouter{self.String()}}
		})
		return f
	})
	_, bID := b.app.self()
	_, cID := c.app.self()
	toB.setDown(false)
	members.routes[cID].setDown(false)
	id, _ := bridgeTo(t, a, cID, "gate", "")
	pick := a.storedProvider(id)
	set := func(name string) {
		a.must("session.update", &apppb.UpdateSession{SessionId: sidA, Router: proto.String(name)})
	}
	answer := func(want keywire.NodeID, engine *fixture, prompt string) {
		t.Helper()
		served := &engine.app.agent("gate").(*caller).served
		before := served.Load()
		a.send(sidA, "hold")
		a.eventually("active turn", func() bool {
			a.app.mu.Lock()
			defer a.app.mu.Unlock()
			return a.app.active[sidA] != nil
		})
		in := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{{Kind: &apppb.BridgeItem_User{User: prompt}}}}
		stopped := false
		send := func(e *apppb.BridgeEvent) error {
			if e.GetError() != nil {
				t.Errorf("bridge refused: %v", e.GetError())
			}
			if prompt == "expiring" && e.GetText() != "" {
				// Cross expiry between the first response and Stop, without
				// waiting for (or initiating) another discovery.
				cache := &a.app.offers
				cache.mu.Lock()
				o := cache.of[bID]
				o.at = time.Now().Add(-candidatesFresh)
				cache.of[bID] = o
				cache.mu.Unlock()
			}
			stopped = e.GetStop() != nil
			if stopped && (prompt == "expiring" || prompt == "hold") {
				checkLiveOffer(t, a.app, bID)
			}
			return nil
		}
		var err error
		if prompt == "hold" {
			done := make(chan error, 1)
			go func() { done <- a.app.answerBridge(a.ctx, pick, sidA, in, send) }()
			a.eventually("B serving its first request", func() bool { return served.Load() > before })
			time.Sleep(candidatesFresh + 100*time.Millisecond)
			// Maintenance must already cover B while C remains the last answer.
			checkLiveOffer(t, a.app, bID)
			a.app.mu.Lock()
			use := a.app.bridgeUsers[sidA]
			previous := use != nil && use.answered == cID
			a.app.mu.Unlock()
			if !previous {
				t.Error("unfinished answer displaced C")
			}
			select {
			case engine.app.agent("gate").(*caller).hold <- struct{}{}:
			case <-a.ctx.Done():
				t.Fatal(a.ctx.Err())
			}
			err = <-done
		} else {
			err = a.app.answerBridge(a.ctx, pick, sidA, in, send)
		}
		select {
		case a.app.agent("gate").(*caller).hold <- struct{}{}:
		case <-a.ctx.Done():
			t.Fatal(a.ctx.Err())
		}
		a.waitIdle(sidA)
		via := a.turnAt(sidA, turnID(a.session(sidA).GetTurns())).GetVia()
		if err != nil || !stopped || served.Load() != before+1 || via.GetNode() != want.String() || via.GetFallback() != "" {
			t.Fatalf("expected answer from %s, got %v, stopped=%v: %v", want.String(), via, stopped, err)
		}
	}
	set("alternate")
	answer(cID, c, "discover")
	// Only observe discovery initiated by the first turn.
	awaitOffer(a, bID)
	if scenario == "long" {
		answer(bID, b, "hold")
	} else {
		answer(bID, b, scenario)
	}
	if rows := a.rows(providers); len(rows) != 1 || rows[id] == nil {
		t.Fatal("only C should have a saved bridge")
	}
	set("sticky")
	if scenario == "idle" {
		time.Sleep(candidatesFresh + 100*time.Millisecond)
	}
	answer(bID, b, "keep previous")
	if scenario != "idle" {
		return
	}
	// Drop B's transport while keeping it in A's roster.
	b.stop()
	link := b.app.Nodes.(*testNodes)
	link.mu.Lock()
	network := link.net
	link.mu.Unlock()
	if err := network.Close(); err != nil {
		t.Fatal(err)
	}
	a.eventually("B discovery failed", func() bool {
		cache := &a.app.offers
		cache.mu.Lock()
		defer cache.mu.Unlock()
		return cache.of[bID].err != nil
	})
	answer(cID, c, "recover")
}

func checkLiveOffer(t *testing.T, a *App, node keywire.NodeID) {
	t.Helper()
	a.offers.mu.Lock()
	o := a.offers.of[node]
	a.offers.mu.Unlock()
	if o.err != nil || o.engines == nil || time.Since(o.at) >= candidatesFresh {
		t.Errorf("no current offer for %s, age %v, error %v", node.String(), time.Since(o.at), o.err)
	}
}
