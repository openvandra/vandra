package plugin

import (
	"errors"
	"math"
	"testing"
)

func TestRevokeTakesEffectAtOnce(t *testing.T) {
	w := newWorld(t)
	for _, perm := range []string{"api.read", "autonomous", "approvals.fail_open"} {
		if err := w.grant(w.input(perm)); err != nil {
			t.Fatal(err)
		}
	}
	for name, by := range map[string]Caller{"temporary device": dev(w.temporary), "lapsed device": dev(w.lapsed), "no one": {}} {
		if _, _, err := w.grants.Revoke(w.ctx, inst, w.gen, "api.read", by); !errors.Is(err, ErrNotPerson) {
			t.Errorf("%s revoked: %v", name, err)
		}
	}
	if _, _, err := w.grants.Revoke(w.ctx, inst, w.gen, "no.such", dev(w.cli)); !errors.Is(err, ErrUnknownPermission) {
		t.Errorf("revoke of an unknown permission: %v", err)
	}
	if _, _, err := w.grants.Revoke(w.ctx, inst, NewGeneration(), "api.read", dev(w.cli)); !errors.Is(err, ErrStaleGeneration) {
		t.Errorf("revoke of another generation: %v", err)
	}
	for _, perm := range []string{"autonomous", "approvals.fail_open"} {
		if _, _, err := w.grants.Revoke(w.ctx, inst, w.gen, perm, dev(w.cli)); err != nil {
			t.Fatal(err)
		}
		if err := w.use(perm); !errors.Is(err, ErrRevoked) {
			t.Errorf("%s used after revoke: %v", perm, err)
		}
	}
	n, _, err := w.grants.Revoke(w.ctx, inst, w.gen, "api.read", Caller{Token: "manage"})
	if err != nil {
		t.Fatalf("MANAGE token revoke: %v", err)
	}
	if err := w.use("api.read"); !errors.Is(err, ErrRevoked) {
		t.Fatalf("used after revoke: %v", err)
	}
	// A grant that did not see the revoke does not undo it.
	if err := w.grant(w.input("api.read")); err != nil {
		t.Fatal(err)
	}
	if err := w.use("api.read"); !errors.Is(err, ErrRevoked) {
		t.Errorf("grant not naming the revoke overrode it: %v", err)
	}
	in := w.input("api.read")
	in.After = map[string]uint64{"n1": n}
	if err := w.grant(in); err != nil {
		t.Fatal(err)
	}
	if err := w.use("api.read"); err != nil {
		t.Errorf("grant naming the revoke: %v", err)
	}
}

// A grant may supersede only revokes taken: one naming more would
// pre-empt every revoke still to come.
func TestGrantSupersedesOnlyRevokesSeen(t *testing.T) {
	w := newWorld(t)
	n, _, err := w.grants.Revoke(w.ctx, inst, w.gen, "api.read", dev(w.cli))
	if err != nil {
		t.Fatal(err)
	}
	for name, after := range map[string]map[string]uint64{
		"beyond this Node's": {"n1": n + 1},
		"the largest":        {"n1": math.MaxUint64},
		"another origin's":   {"n2": 1},
		"a zero":             {"n1": 0},
		"an unknown zero":    {"n2": 0},
	} {
		in := w.input("api.read")
		in.After = after
		if _, _, err := w.grants.Grant(w.ctx, in, dev(w.cli)); !errors.Is(err, ErrAfter) {
			t.Errorf("%s: %v", name, err)
		}
		crit := w.input("approvals.fail_open")
		crit.After = after
		if _, _, err := w.grants.Grant(w.ctx, crit, dev(w.cli)); !errors.Is(err, ErrAfter) {
			t.Errorf("%s proposed: %v", name, err)
		}
	}
}

func TestRevokesOfEndedGenerationsAreDropped(t *testing.T) {
	w := newWorld(t)
	if _, _, err := w.grants.Revoke(w.ctx, inst, w.gen, "api.read", dev(w.cli)); err != nil {
		t.Fatal(err)
	}
	w.gen = NewGeneration()
	w.install(w.gen, "api.read")
	if _, _, err := w.grants.Revoke(w.ctx, inst, w.gen, "api.read", dev(w.cli)); err != nil {
		t.Fatal(err)
	}
	if len(w.grants.revokes) != 1 {
		t.Errorf("%d revoked permissions held, the ended generation's kept", len(w.grants.revokes))
	}
}

// A revoke of the old generation paused across a reinstall must not drop
// the new generation's revoke when it resumes.
func TestRevokePausedAcrossAReinstallKeepsTheNewGenerations(t *testing.T) {
	w := newWorld(t)
	old, g2 := w.gen, NewGeneration()
	done := make(chan error, 1)
	w.reg.pauseAfter(instancePrefix+inst, func() {
		w.install(g2, "api.read")
		go func() {
			_, _, err := w.grants.Revoke(w.ctx, inst, g2, "api.read", dev(w.cli))
			done <- err
		}()
	})
	if _, _, err := w.grants.Revoke(w.ctx, inst, old, "api.read", dev(w.cli)); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	w.gen = g2
	if err := w.grant(w.input("api.read")); err != nil {
		t.Fatal(err)
	}
	if err := w.use("api.read"); !errors.Is(err, ErrRevoked) {
		t.Errorf("the new generation's revoke was dropped: %v", err)
	}
}
