package app

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/router"
)

func init() {
	if len(os.Args) == 2 && os.Args[1] == "router-sticky-fixture" {
		if router.ServeSticky(os.Stdin, os.Stdout) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
}
func TestRouterKeepsTheAnsweringUpstreamThroughContinuations(t *testing.T) {
	p, err := router.Start(t.Context(), "sticky", []string{os.Args[0], "router-sticky-fixture"})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	one, two, _, twoNodes := newNodeFixtures(t, withBridges(t), func(a *App) { a.Routers = map[string]*router.Plugin{"sticky": p} })
	// A shared default is a Network setting, rather than a picker mutation.
	one.must("router.save", &apppb.SaveRouter{Router: "sticky"})
	two.app.pullAllRouters(two.ctx)
	if err := two.srv.Update(two.ctx, func(tx state.Tx) error {
		d, err := loadRouterSettings(tx)
		if err == nil && d.GetRouter() != "sticky" {
			t.Fatalf("Network default not shared: %+v", d)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	one.reject("invalid", "session.router", &apppb.SetRouter{SessionId: sidA, Router: "missing"})
	one.must("session.router", &apppb.SetRouter{SessionId: sidA, Router: "manual"})
	if one.session(sidA).GetRouter() != "manual" {
		t.Fatal("override not stored")
	}
	one.must("session.router", &apppb.SetRouter{SessionId: sidA})
	id, _ := bridgeTo(t, one, twoNodes.self, "gate", "")
	picked := one.storedProvider(id)
	one.send(sidA, "hold")
	deadline := time.Now().Add(3 * time.Second)
	var running *turn
	for running == nil {
		one.app.mu.Lock()
		running = one.app.active[sidA]
		one.app.mu.Unlock()
		if time.Now().After(deadline) {
			t.Fatal("turn did not start")
		}
		time.Sleep(time.Millisecond)
	}
	running.routeMu.Lock()
	_, busy := one.app.routeBridge(one.ctx, picked, sidA, &apppb.BridgeTurn{})
	running.routeMu.Unlock()
	if !errors.Is(busy, errRouterBusy) {
		t.Fatalf("concurrent routing was queued: %v", busy)
	}
	in := &apppb.BridgeTurn{Model: "synthetic-model"}
	selected, err := one.app.routeBridge(one.ctx, picked, sidA, in)
	if err != nil || selected == nil || selected.provider.GetNode() != picked.GetNode() {
		t.Fatalf("first selection %+v: %v", selected, err)
	}
	// Changing the user's pick during this turn cannot move a tool continuation.
	other := &apppb.Provider{Node: picked.GetNode(), Engine: "different"}
	again, err := one.app.routeBridge(one.ctx, other, sidA, &apppb.BridgeTurn{Model: "changed"})
	if err != nil || again != selected {
		t.Fatalf("continuation moved: %+v (%v)", again, err)
	}
	one.app.agent("gate").(*caller).hold <- struct{}{}
	one.waitIdle(sidA)
	via := one.turnAt(sidA, turnID(one.session(sidA).GetTurns())).GetVia()
	if via.GetNode() != picked.GetNode() || via.GetAgent() != "gate" || via.GetModel() != "synthetic-model" {
		t.Fatalf("answer not recorded: %+v", via)
	}
}
