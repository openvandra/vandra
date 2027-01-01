package app

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/plugin"
	"github.com/openvandra/vandra/internal/app/internal/registrar"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/router"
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
	one.reject("invalid", "router.save", &apppb.SaveRouter{Router: "sticky", Confirm: true})
}

func TestRouterTableReplacementRequiresConfirmation(t *testing.T) {
	f := newFixture(t)
	loadedPlugins(t, f)
	node := f.app.selfID()
	for _, id := range []string{"sticky", "manual", ""} {
		f.must("router.save", &apppb.SaveRouter{Nodes: map[string]string{node: "sticky"}, Confirm: true})
		f.reject("invalid", "router.save", &apppb.SaveRouter{Router: id})
		v, _, err := f.app.loadRouterDefault(f.ctx, loadedPlugins(t, f).reg)
		if err != nil || v.Nodes[node] != "sticky" {
			t.Fatal(v, err)
		}
		f.must("router.save", &apppb.SaveRouter{Router: id, Confirm: true})
		v, _, err = f.app.loadRouterDefault(f.ctx, loadedPlugins(t, f).reg)
		if err != nil || len(v.Nodes) != 0 {
			t.Fatal(v, err)
		}
	}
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

func TestRouterSyncRejectsInvalidOrUncommittedTables(t *testing.T) {
	f := newFixture(t)
	p := loadedPlugins(t, f)
	f.must("router.save", &apppb.SaveRouter{Router: "sticky"})
	original, _, err := f.app.loadRouterDefault(f.ctx, p.reg)
	if err != nil {
		t.Fatal(err)
	}
	a, b := f.app.selfID(), uri.NewID().String()
	large := map[string]string{}
	for range maxRouterBindings {
		node := uri.NewID().String()
		large[node] = strings.Repeat("a", 64) + "@" + node
	}
	receive := func(rows map[string]string) error {
		return f.app.receiveRouter(f.ctx, mustMarshal(&apppb.RouterSettings{ChangedMs: original.ChangedMs + 1, ExplicitDefault: true, Nodes: rows}))
	}
	for _, rows := range []map[string]string{{a: "cost@" + b}, {"bad": "sticky"}, {a: "cost"}, {a: strings.Repeat("a", 32<<10) + "@" + a}, large} {
		if err := receive(rows); err == nil {
			t.Fatal("accepted malformed table", len(rows))
		}
	}
	valid := map[string]string{a: "sticky"}
	f.app.plugins.Store(&plugins{manifests: p.manifests, reg: unavailableWriter{p.reg}, grants: p.grants})
	for range 2 {
		if err := receive(valid); err == nil {
			t.Fatal("acknowledged failed import")
		}
	}
	if err := f.app.loadPlugins(f.ctx); err != nil {
		t.Fatal(err)
	}
	v, _, err := f.app.loadRouterDefault(f.ctx, loadedPlugins(t, f).reg)
	if err != nil || v.Hash != original.Hash {
		t.Fatal(v, err)
	}
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		d, err := loadRouterSettings(tx)
		if err == nil && routerHash(d) != original.Hash {
			t.Fatal("published a rejected setting")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := receive(valid); err != nil {
		t.Fatal(err)
	}
}

func TestRouterManifestIdentity(t *testing.T) {
	raw, err := os.ReadFile("internal/plugin/shipped/sticky.json")
	if err != nil {
		t.Fatal(err)
	}
	m, err := plugin.ParseManifest([]byte(strings.Replace(string(raw), `"sticky"`, `"sample-route"`, 1)), true)
	if err != nil {
		t.Fatal(err)
	}
	manifests := map[string]*plugin.Manifest{m.ID: m}
	routers, err := bindRouters(manifests)
	if err != nil {
		t.Fatal(err)
	}
	f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.inproc = routers })
	original := loadedPlugins(t, f)
	p, err := f.app.bindPlugins(manifests)
	if err != nil {
		t.Fatal(err)
	}
	p.reg, p.local, p.grants = original.reg, original.local, original.grants
	seedConfig(t, p, m.ID, configAdapter{})
	f.app.plugins.Store(p)
	in, err := p.grants.Enabled(f.ctx, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	detail := f.app.instanceView(p, in)
	if detail.SettingsPage != "providers" || !detail.Hosted || !f.app.HasShippedRouter(m.ID) {
		t.Fatal(detail)
	}
	settings := &apppb.RouterSettings{Router: m.ID, ExplicitDefault: true, ChangedMs: 10}
	r, instance, why, id := f.app.defaultRouter(f.ctx, settings)
	if r == nil || !instance || why != "" || id != m.ID || r.Info().ID != m.ID {
		t.Fatalf("unavailable router %q: %s", id, why)
	}
	pick, prev := strings.Repeat("a", 64), strings.Repeat("b", 64)
	request := router.RouteRequest{Pick: pick, Previous: prev, Candidates: []router.Candidate{{ID: pick}, {ID: prev}}}
	if d, err := r.Decide(f.ctx, request); err != nil || d.Candidate != prev {
		t.Fatal(d, err)
	}
	self := f.app.selfID()
	table := &apppb.RouterSettings{ExplicitDefault: true, Nodes: map[string]string{self: m.ID}}
	if _, err := p.routerEntry(table, self, false, false); err != nil {
		t.Fatal(err)
	}
	table.Nodes[self] = m.ID + "@" + self
	if _, err := p.routerEntry(table, self, false, false); err == nil {
		t.Fatal("accepted a shipped router as a local command")
	}
	if _, _, err := p.grants.Disable(f.ctx, m.ID, plugin.Caller{Device: &plugin.Device{Key: "c1", Member: true}}); err != nil {
		t.Fatal(err)
	}
	if r, _, why, _ := f.app.defaultRouter(f.ctx, settings); r != nil || why != routeDisabled {
		t.Fatal("disabled router still selected", why)
	}
	bad := *m
	bad.Contributes = plugin.Contributes{plugin.KindRouter: []byte(`{"strategy":"unknown"}`)}
	if _, err := bindRouters(map[string]*plugin.Manifest{bad.ID: &bad}); err == nil {
		t.Fatal("accepted unknown strategy")
	}
}
