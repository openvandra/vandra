package plugin

import (
	"errors"
	"fmt"
	"math"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/registrar"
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
	in.After = map[string]uint64{"n1": n.N}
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
		"beyond this Node's": {"n1": n.N + 1},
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
// the new generation's revoke when it resumes. The new generation's
// revoke runs within the pause unless the paused revoke holds the revoke
// table's lock there, which forces it to wait its turn: either way the
// order is fixed, never left to the scheduler.
func TestRevokePausedAcrossAReinstallKeepsTheNewGenerations(t *testing.T) {
	w := newWorld(t)
	old, g2 := w.gen, NewGeneration()
	revokeG2 := func() error {
		_, _, err := w.grants.Revoke(w.ctx, inst, g2, "api.read", dev(w.cli))
		return err
	}
	done := make(chan error, 1)
	w.reg.pauseAfter(instancePrefix+inst, func() {
		w.install(g2, "api.read")
		if !w.grants.mu.TryLock() {
			go func() { done <- revokeG2() }()
			return
		}
		w.grants.mu.Unlock()
		done <- revokeG2()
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

// A use that read a revoked grant before a reinstall, whose new
// generation's revoke retired the old one's, must not find the grant
// usable when it resumes.
func TestUsePausedAcrossAReinstallStaysRevoked(t *testing.T) {
	w := newWorld(t)
	if err := w.grant(w.input("api.read")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.grants.Revoke(w.ctx, inst, w.gen, "api.read", dev(w.cli)); err != nil {
		t.Fatal(err)
	}
	w.reg.pauseAfter(registrar.GrantPrefix(inst, w.gen.String())+"api.read/", func() {
		g2 := NewGeneration()
		w.install(g2, "api.read")
		if _, _, err := w.grants.Revoke(w.ctx, inst, g2, "api.read", dev(w.cli)); err != nil {
			t.Error(err)
		}
	})
	if err := w.use("api.read"); !errors.Is(err, ErrNotGranted) {
		t.Errorf("the old generation's revoked grant was used: %v", err)
	}
}

// A permission the manifest stopped asking for keeps its revoke: an
// update asking for it again must not revive its grant.
func TestRevokeOutlivesAManifestThatStopsAsking(t *testing.T) {
	w := newWorld(t)
	for _, perm := range []string{"api.read", "autonomous"} {
		if err := w.grant(w.input(perm)); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := w.grants.Revoke(w.ctx, inst, w.gen, "api.read", dev(w.cli)); err != nil {
		t.Fatal(err)
	}
	w.install(w.gen, "autonomous")
	if _, _, err := w.grants.Revoke(w.ctx, inst, w.gen, "autonomous", dev(w.cli)); err != nil {
		t.Fatal(err)
	}
	w.install(w.gen, "api.read", "autonomous")
	if err := w.use("api.read"); !errors.Is(err, ErrRevoked) {
		t.Errorf("the grant came back with the manifest: %v", err)
	}
}

// A revoke table filled by a MANAGE token must not let a revoke fail
// open: room is made from instances that ended, and failing that the
// grant itself ends.
func TestAFullRevokeTableStillRevokes(t *testing.T) {
	w := newWorld(t)
	manage := Caller{Token: "manage"}
	if _, _, err := w.grants.Revoke(w.ctx, inst, w.gen, "api.control", manage); !errors.Is(err, ErrNotAsked) {
		t.Errorf("revoke of a permission the manifest does not ask for: %v", err)
	}
	fillers := w.fillRevokes(manage)

	if err := w.grant(w.input("api.read")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.grants.Revoke(w.ctx, inst, w.gen, "api.read", manage); err != nil {
		t.Fatalf("revoke with the table full: %v", err)
	}
	if err := w.use("api.read"); !errors.Is(err, ErrNotGranted) {
		t.Errorf("granted after a revoke with the table full: %v", err)
	}

	w.commitInstance(Instance{ID: fillers[0], Removed: true})
	if err := w.grant(w.input("api.read")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.grants.Revoke(w.ctx, inst, w.gen, "api.read", manage); err != nil {
		t.Fatal(err)
	}
	if err := w.use("api.read"); !errors.Is(err, ErrRevoked) {
		t.Errorf("no room made from a removed instance's revokes: %v", err)
	}
}

// A grant checked before the full table's revoke ended the grants must
// not land after it: no revoke is held for it to be refused by.
func TestGrantCheckedBeforeAFullTableRevokeDoesNotLand(t *testing.T) {
	w := newWorld(t)
	manage := Caller{Token: "manage"}
	w.reg.pauseAfter(instancePrefix+inst, func() {
		w.fillRevokes(manage)
		if _, _, err := w.grants.Revoke(w.ctx, inst, w.gen, "api.read", manage); err != nil {
			t.Error(err)
		}
	})
	if _, _, err := w.grants.Grant(w.ctx, w.input("api.read"), dev(w.cli)); !errors.Is(err, registrar.ErrStaleInstance) {
		t.Errorf("grant checked before the revoke: %v", err)
	}
	if err := w.use("api.read"); !errors.Is(err, ErrNotGranted) {
		t.Errorf("granted after the revoke: %v", err)
	}
}

// A revoke drops the proposals of its permission waiting, whether it
// keeps a revoke or ends the grants; a full table's revoke of another
// permission moves the instance on, so no proposal made before it is
// confirmed either.
func TestRevokeDropsProposalsWaiting(t *testing.T) {
	w := newWorld(t)
	manage := Caller{Token: "manage"}
	confirm := func(id string) error {
		_, err := w.grants.Confirm(w.ctx, Confirmation{Proposal: id, Typed: inst}, w.app)
		return err
	}
	id := w.propose(w.input("approvals.fail_open"), dev(w.cli))
	if _, _, err := w.grants.Revoke(w.ctx, inst, w.gen, "approvals.fail_open", manage); err != nil {
		t.Fatal(err)
	}
	if err := confirm(id); !errors.Is(err, ErrNoProposal) {
		t.Errorf("confirmed after a revoke: %v", err)
	}

	w = newWorld(t)
	dropped := w.propose(w.input("approvals.fail_open"), dev(w.cli))
	w.fillRevokes(manage)
	r, _, err := w.grants.Revoke(w.ctx, inst, w.gen, "approvals.fail_open", manage)
	if err != nil || !r.Ended {
		t.Fatalf("revoke with the table full: %+v %v", r, err)
	}
	if err := confirm(dropped); !errors.Is(err, ErrNoProposal) {
		t.Errorf("confirmed after a full table's revoke: %v", err)
	}
	if err := w.use("approvals.fail_open"); !errors.Is(err, ErrNotGranted) {
		t.Errorf("granted after a full table's revoke: %v", err)
	}
	stale := w.propose(w.input("approvals.fail_open"), dev(w.cli))
	if _, _, err := w.grants.Revoke(w.ctx, inst, w.gen, "api.read", manage); err != nil {
		t.Fatal(err)
	}
	if err := confirm(stale); !errors.Is(err, registrar.ErrStaleInstance) {
		t.Errorf("confirmed after the instance moved on: %v", err)
	}
}

// fillRevokes fills the revoke table with revokes of active instances,
// answering their ids.
func (w *world) fillRevokes(by Caller) []string {
	w.t.Helper()
	var all []any
	for name := range permissions {
		all = append(all, name)
	}
	var fillers []string
	for i := 0; len(w.grants.revokes) < maxRevokes; i++ {
		id, gen := fmt.Sprintf("filler%d", i), NewGeneration()
		w.installAs(id, gen, all...)
		fillers = append(fillers, id)
		for name := range permissions {
			if len(w.grants.revokes) == maxRevokes {
				break
			}
			if _, _, err := w.grants.Revoke(w.ctx, id, gen, name, by); err != nil {
				w.t.Fatal(err)
			}
		}
	}
	return fillers
}
