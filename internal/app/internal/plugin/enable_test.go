package plugin

import (
	"errors"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/registrar"
)

func TestDisableStopsAtOnceAndOnlyAPersonEnables(t *testing.T) {
	w := newWorld(t)
	if err := w.grant(w.input("api.read")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.grants.Disable(w.ctx, inst, dev(w.temporary)); !errors.Is(err, ErrNotPerson) {
		t.Errorf("temporary device disabled: %v", err)
	}
	// The document cannot be written: the disable still holds here.
	w.reg.fail = registrar.ErrUnavailable
	d, _, err := w.grants.Disable(w.ctx, inst, Caller{Token: "manage"})
	w.reg.fail = nil
	if err != nil || d.Committed || d.Err == nil {
		t.Fatalf("disable with the document unwritable: %+v %v", d, err)
	}
	if _, err := w.grants.Enabled(w.ctx, inst); !errors.Is(err, ErrDisabled) {
		t.Errorf("runs after a local disable: %v", err)
	}
	if err := w.use("api.read"); !errors.Is(err, ErrDisabled) {
		t.Errorf("permission used while disabled: %v", err)
	}
	if _, err := w.grants.Enable(w.ctx, inst, Caller{Token: "manage"}); !errors.Is(err, ErrNotPerson) {
		t.Errorf("token enabled: %v", err)
	}
	w.reg.fresh = false
	if _, err := w.grants.Enable(w.ctx, inst, dev(w.cli)); !errors.Is(err, registrar.ErrUnavailable) {
		t.Errorf("enabled on a Node that is not fresh: %v", err)
	}
	w.reg.fresh = true
	if _, err := w.grants.Enable(w.ctx, inst, dev(w.cli)); err != nil {
		t.Fatal(err)
	}
	if err := w.use("api.read"); err != nil {
		t.Errorf("not usable once enabled: %v", err)
	}
	d, _, err = w.grants.Disable(w.ctx, inst, dev(w.phone))
	if err != nil || !d.Committed {
		t.Fatalf("disable: %+v %v", d, err)
	}
	in, err := LoadInstance(w.ctx, w.reg, inst)
	if err != nil || !in.Disabled {
		t.Fatalf("document after disable: %+v %v", in, err)
	}
	// A reinstall is a new generation: the old one's local disable ends.
	w.gen = NewGeneration()
	w.install(w.gen, "api.read")
	if _, err := w.grants.Enabled(w.ctx, inst); err != nil {
		t.Errorf("new generation disabled by the old one's disable: %v", err)
	}
}

func TestSeedShippedKeepsWhatTheDocumentHolds(t *testing.T) {
	w := newWorld(t)
	if err := w.grants.SeedShipped(w.ctx); err != nil {
		t.Fatal(err)
	}
	first, err := LoadInstance(w.ctx, w.reg, "sticky")
	if err != nil || first.Disabled {
		t.Fatalf("sticky seeded: %+v %v", first, err)
	}
	if _, _, err := w.grants.Disable(w.ctx, "sticky", dev(w.cli)); err != nil {
		t.Fatal(err)
	}
	if err := w.grants.SeedShipped(w.ctx); err != nil {
		t.Fatal(err)
	}
	again, _ := LoadInstance(w.ctx, w.reg, "sticky")
	if again.Generation != first.Generation || !again.Disabled {
		t.Errorf("a second seed changed the instance: %+v", again)
	}
	if first.Kind() != KindRouter {
		t.Errorf("sticky kind %q", first.Kind())
	}
}

func TestAutoCompactPreservesDisableOnRename(t *testing.T) {
	w := newWorld(t)
	w.commitInstance(Instance{ID: "idle-compact", Generation: w.gen, Disabled: true})
	if err := w.grants.SeedShipped(w.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := w.grants.Enabled(w.ctx, "auto-compact"); !errors.Is(err, ErrDisabled) {
		t.Fatal(err)
	}
	all, err := Instances(w.ctx, w.reg)
	if err != nil {
		t.Fatal(err)
	}
	for _, in := range all {
		if in.ID == "idle-compact" {
			t.Fatal("retired policy still listed")
		}
	}
	if _, err := w.grants.Enable(w.ctx, "auto-compact", dev(w.cli)); err != nil {
		t.Fatal(err)
	}
	if err := w.grants.SeedShipped(w.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := w.grants.Enabled(w.ctx, "auto-compact"); err != nil {
		t.Fatal(err)
	}
}

func TestExclusiveProviderPlaneRejectsSecondEnabledInstance(t *testing.T) {
	w := newWorld(t)
	w.commitInstance(Instance{ID: "provider-a", Generation: NewGeneration(), ContributionKind: KindProviderPlane})
	w.commitInstance(Instance{ID: "provider-b", Generation: NewGeneration(), ContributionKind: KindProviderPlane, Disabled: true})

	if _, err := w.grants.Enable(w.ctx, "provider-b", dev(w.cli)); !errors.Is(err, ErrExclusiveConflict) {
		t.Fatalf("Enable(provider-b) while provider-a active = %v, want ErrExclusiveConflict", err)
	}
	// Disabling provider-a frees the exclusive slot so provider-b can be enabled.
	if _, _, err := w.grants.Disable(w.ctx, "provider-a", dev(w.cli)); err != nil {
		t.Fatalf("Disable(provider-a): %v", err)
	}
	if _, err := w.grants.Enable(w.ctx, "provider-b", dev(w.cli)); err != nil {
		t.Fatalf("Enable(provider-b) after provider-a disabled: %v", err)
	}
}
