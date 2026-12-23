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
	// A failed write cannot acknowledge a revoke or clear a disable.
	w.grants.Keep = func(Held) error { return errors.New("disk full") }
	r, _, err := w.grants.Revoke(w.ctx, "second", installSecond, "api.read", dev(w.cli))
	if err == nil || r.N != 0 {
		t.Fatalf("unkept revoke: %+v %v", r, err)
	}
	if _, err := w.grants.Enable(w.ctx, "second", dev(w.cli)); err == nil {
		t.Fatal("enabled despite failed clear")
	}
	for range 2 {
		if _, err := w.grants.Enabled(w.ctx, "second"); !errors.Is(err, ErrDisabled) {
			t.Fatal(err)
		}
		w.grants = &Grants{Registrar: w.reg, Node: "n1"}
		w.grants.Restore(kept)
	}

}

func TestRevokeInFlightCannotBeSuperseded(t *testing.T) {
	w := newWorld(t)
	in := w.input("api.read")
	if err := w.grant(in); err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	w.grants.Keep = func(Held) error { close(entered); <-release; return errors.New("disk full") }
	done := make(chan error, 1)
	go func() { _, _, err := w.grants.Revoke(w.ctx, inst, w.gen, in.Permission, dev(w.cli)); done <- err }()
	<-entered
	in.After = map[string]uint64{"n1": 1}
	err := w.grant(in)
	close(release)
	if fail := <-done; fail == nil || !errors.Is(err, ErrAfter) {
		t.Fatalf("revoke %v, grant %v", fail, err)
	}
	if err := w.use(in.Permission); err != nil {
		t.Fatal(err)
	}
	w.grants.Keep = func(Held) error { return nil }
	r, _, err := w.grants.Revoke(w.ctx, inst, w.gen, in.Permission, dev(w.cli))
	if err != nil || r.N <= 1 || !errors.Is(w.use(in.Permission), ErrRevoked) {
		t.Fatal(r, err)
	}
}
