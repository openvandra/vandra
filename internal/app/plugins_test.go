package app

import (
	"errors"
	"testing"

	"github.com/Bowl42/vandra/internal/app/internal/plugin"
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
