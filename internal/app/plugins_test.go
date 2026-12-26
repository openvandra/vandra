package app

import (
	"errors"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/plugin"
	"github.com/openvandra/vandra/internal/app/internal/registrar"
)

// loadedPlugins waits for f's Run to load its plugins.
func loadedPlugins(t *testing.T, f *fixture) *plugins {
	t.Helper()
	waitForWatch(t, f.ctx, func() bool { return f.app.plugins.Load() != nil })
	return f.app.plugins.Load()
}

func TestPluginStateOutlivesARestart(t *testing.T) {
	f := newFixture(t)
	p := loadedPlugins(t, f)
	before, err := plugin.LoadInstance(f.ctx, p.reg, "sticky")
	if err != nil {
		t.Fatal(err)
	}
	cli := plugin.Device{Key: "c1", Member: true}
	if _, _, err := p.grants.Disable(f.ctx, "sticky", plugin.Caller{Device: &cli}); err != nil {
		t.Fatal(err)
	}
	f.stop()

	// The Node starts again over the same store.
	a := New()
	a.srv = openState(a, f.store)
	if err := a.loadPlugins(f.ctx); err != nil {
		t.Fatal(err)
	}
	again := a.plugins.Load()
	after, err := plugin.LoadInstance(f.ctx, again.reg, "sticky")
	if err != nil || after.Generation != before.Generation {
		t.Fatalf("sticky seeded anew after a restart: %+v %v", after, err)
	}
	if _, err := again.grants.Enabled(f.ctx, "sticky"); !errors.Is(err, plugin.ErrDisabled) {
		t.Errorf("sticky runs after a restart: %v", err)
	}
	if len(again.held) == 0 {
		t.Error("the disable taken here was not kept")
	}
}

// crowdedNode has an id of its own, and other owners in its roster that
// are all in conflict, so it can reach none.
type crowdedNode struct{ loneNode }

func (crowdedNode) Alone() bool { return false }

// Widening is a single Node's to do on its own only while its Network has
// no other: a conflict that hides the others does not make it one.
// Narrowing goes on.
func TestOnlyANodeAloneWidensWithoutAGroup(t *testing.T) {
	for name, tc := range map[string]struct {
		nodes Nodes
		want  error
	}{
		"the only Node":                   {loneNode{}, nil},
		"a Node without an id":            {unnamedNode{}, registrar.ErrUnavailable},
		"a Node whose others are at odds": {crowdedNode{}, registrar.ErrUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixtureWith(t, func(g *gate) Agent { return g }, func(a *App) { a.Nodes = tc.nodes })
			p := loadedPlugins(t, f)
			by := plugin.Caller{Device: &plugin.Device{Key: "c1", Member: true}}
			if _, _, err := p.grants.Disable(f.ctx, "sticky", by); err != nil {
				t.Fatalf("disable: %v", err)
			}
			if _, err := p.grants.Enable(f.ctx, "sticky", by); !errors.Is(err, tc.want) {
				t.Fatalf("enable: %v, want %v", err, tc.want)
			}
			if _, current := p.reg.StampAge(); current != (tc.want == nil) {
				t.Fatalf("its document is current: %v", current)
			}
		})
	}
}
