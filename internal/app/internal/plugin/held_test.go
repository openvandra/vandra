package plugin

import (
	"errors"
	"testing"
)

func TestRevokesAndDisablesOutliveARestart(t *testing.T) {
	w := newWorld(t)
	var kept Held
	w.grants.Keep = func(h Held) error { kept = h; return nil }
	if err := w.grant(w.input("api.read")); err != nil {
		t.Fatal(err)
	}
	installSecond := NewGeneration()
	w.installAs("second", installSecond, "api.read")
	if _, _, err := w.grants.Revoke(w.ctx, inst, w.gen, "api.read", dev(w.cli)); err != nil {
		t.Fatal(err)
	}
	w.reg.fail = errors.New("unwritable")
	if _, _, err := w.grants.Disable(w.ctx, "second", dev(w.cli)); err != nil {
		t.Fatal(err)
	}
	w.reg.fail = nil

	// The Node restarts: a new Grants over the same document.
	w.grants = &Grants{Registrar: w.reg, Node: "n1", Now: w.grants.Now}
	w.grants.Restore(kept)
	if err := w.use("api.read"); !errors.Is(err, ErrRevoked) {
		t.Errorf("revoke forgotten by a restart: %v", err)
	}
	if _, err := w.grants.Enabled(w.ctx, "second"); !errors.Is(err, ErrDisabled) {
		t.Errorf("disable forgotten by a restart: %v", err)
	}
	// A revoke the Node could not keep is still taken.
	w.grants.Keep = func(Held) error { return errors.New("disk full") }
	r, _, err := w.grants.Revoke(w.ctx, "second", installSecond, "api.read", dev(w.cli))
	if err != nil || r.Unkept == nil {
		t.Fatalf("unkept revoke: %+v %v", r, err)
	}
}
