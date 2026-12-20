package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Bowl42/vandra/internal/app/internal/plugin"
	"github.com/Bowl42/vandra/internal/app/internal/registrar"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/router"
)

// boundRouter is an external router bound to this Node.
type boundRouter struct{ id string }

func (r boundRouter) Info() router.RouterInfo { return router.RouterInfo{ID: r.id, Name: r.id} }
func (r boundRouter) Decide(_ context.Context, q router.RouteRequest) (router.RouteDecision, error) {
	return router.RouteDecision{Candidate: q.Pick}, nil
}
func (boundRouter) Close() {}

func TestRouterDefaultResolvesOnEachNode(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Routers = map[string]router.Router{"cost": boundRouter{"cost"}} })
	p := loadedPlugins(t, f)
	a := f.app
	r, instance, why, _ := a.defaultRouter(f.ctx, &apppb.RouterSettings{Router: "sticky", ChangedMs: 10})
	if r == nil || !instance || why != "" {
		t.Fatalf("sticky default: %v %v %q", r, instance, why)
	}
	if v, _, _ := a.loadRouterDefault(f.ctx, p.reg); v.Instance != "sticky" {
		t.Errorf("a single Node's default is not the Network instance: %+v", v)
	}
	// An older setting does not replace a newer default.
	if r, _, _, _ := a.defaultRouter(f.ctx, &apppb.RouterSettings{Router: "cost", ChangedMs: 5}); r == nil || r.Info().ID != "sticky" {
		t.Errorf("older setting replaced the default: %v", r)
	}
	cli := plugin.Device{Key: "c1", Member: true}
	if _, _, err := p.grants.Disable(f.ctx, "sticky", plugin.Caller{Device: &cli}); err != nil {
		t.Fatal(err)
	}
	if r, _, why, id := a.defaultRouter(f.ctx, &apppb.RouterSettings{Router: "sticky", ChangedMs: 10}); r != nil || why != routeDisabled || id != "sticky" {
		t.Errorf("disabled default answered: %v %q", r, why)
	}
	if err := a.checkRouterDefault(f.ctx, &apppb.SaveRouter{Router: "sticky"}); err == nil || !strings.Contains(err.Error(), a.selfID()) {
		t.Errorf("a disabled default accepted, or the Node not named: %v", err)
	}
	// An external router is bound to its Node.
	if r, instance, _, _ := a.defaultRouter(f.ctx, &apppb.RouterSettings{Router: "cost", ChangedMs: 20}); r == nil || instance {
		t.Fatalf("external default: %v %v", r, instance)
	}
	v, rev, _ := a.loadRouterDefault(f.ctx, p.reg)
	if v.Nodes[a.selfID()] != "cost@"+a.selfID() {
		t.Errorf("external default not bound to this Node: %+v", v)
	}
	v.Nodes = map[string]string{a.selfID(): "cost@elsewhere"}
	b, _ := json.Marshal(v)
	if _, err := p.reg.Commit(f.ctx, registrar.Command{Kind: registrar.KindPut, Key: routerDefaultKey, IfRevision: rev, Value: b}); err != nil {
		t.Fatal(err)
	}
	if r, _, why, _ := a.defaultRouter(f.ctx, &apppb.RouterSettings{Router: "cost", ChangedMs: 20}); r != nil || why != routeMissing {
		t.Errorf("another Node's router taken by its id: %v %q", r, why)
	}
}

func TestRouterDefaultChecksEverySessionNode(t *testing.T) {
	first := true
	one, two, _, _ := newNodeFixtures(t, func(a *App) {
		if first {
			a.Routers = map[string]router.Router{"cost": boundRouter{"cost"}}
			first = false
		}
	})
	a, b := one.app.selfID(), two.app.selfID()
	p := loadedPlugins(t, one)
	q := loadedPlugins(t, two)
	if err := one.do("router.save", &apppb.SaveRouter{Router: "cost"}); err == nil || !strings.Contains(err.Error(), b) {
		t.Fatal("missing Node not reported", err)
	}
	m := &apppb.SaveRouter{Nodes: map[string]string{a: "cost@" + a, b: "sticky"}}
	one.reject("invalid", "router.save", m)
	m.Confirm = true
	m.Nodes[b] = "cost@" + b
	one.reject("invalid", "router.save", m)
	delete(m.Nodes, b)
	one.reject("invalid", "router.save", m)
	m.Nodes[b] = "sticky"
	one.must("router.save", m)
	two.app.pullAllRouters(two.ctx)
	for _, reg := range []registrar.Registrar{p.reg, q.reg} {
		v, _, err := one.app.loadRouterDefault(one.ctx, reg)
		if err != nil || v.Nodes[a] != "cost@"+a || v.Nodes[b] != "sticky" {
			t.Fatal(v, err)
		}
	}
	if _, _, err := q.grants.Disable(two.ctx, "sticky", plugin.Caller{Token: "manage"}); err != nil {
		t.Fatal(err)
	}
	one.reject("invalid", "router.save", &apppb.SaveRouter{Router: "sticky"})
}

func TestRouterDefaultEqualTimeConvergesAcrossRestart(t *testing.T) {
	f := newFixture(t)
	loadedPlugins(t, f)
	loser, winner := &apppb.RouterSettings{Router: "sticky", ChangedMs: 1}, &apppb.RouterSettings{Router: "manual", ChangedMs: 1}
	if routerHash(loser) > routerHash(winner) {
		loser, winner = winner, loser
	}
	for _, d := range []*apppb.RouterSettings{loser, winner, loser} {
		if err := f.app.loadPlugins(f.ctx); err != nil {
			t.Fatal(err)
		}
		if err := f.app.importRouterDefault(f.ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.app.loadPlugins(f.ctx); err != nil {
		t.Fatal(err)
	}
	v, _, err := f.app.loadRouterDefault(f.ctx, loadedPlugins(t, f).reg)
	if err != nil || v.Hash != routerHash(winner) || (v.Instance == "sticky") != (winner.Router == "sticky") {
		t.Fatal(v, err)
	}
}
