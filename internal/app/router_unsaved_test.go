package app

import (
	"context"
	"testing"
	"time"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/router"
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
		err := a.app.answerBridge(a.ctx, pick, sidA, in, func(e *apppb.BridgeEvent) error {
			if e.GetError() != nil {
				t.Errorf("bridge refused: %v", e.GetError())
			}
			stopped = e.GetStop() != nil
			return nil
		})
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
	answer(bID, b, "choose alternate")
	if rows := a.rows(providers); len(rows) != 1 || rows[id] == nil {
		t.Fatal("only C should have a saved bridge")
	}
	set("sticky")
	time.Sleep(candidatesFresh + 100*time.Millisecond)
	answer(bID, b, "keep previous")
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
