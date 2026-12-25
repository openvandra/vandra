package plugin

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/registrar"
)

func TestWhoMayGrantEachTier(t *testing.T) {
	w := newWorld(t)
	for _, c := range []struct {
		name string
		by   Caller
		ok   bool
	}{
		{"token", Caller{Token: "tok"}, false},
		{"temporary device", dev(w.temporary), false},
		{"lapsed device", dev(w.lapsed), false},
		{"node command line", dev(w.cli), true},
		{"desktop app", dev(w.app), true},
		{"permanent device", dev(w.phone), true},
	} {
		for _, perm := range []string{"api.read", "autonomous", "approvals.fail_open"} {
			id, recs, err := w.grants.Grant(w.ctx, w.input(perm), c.by)
			if c.ok != (err == nil) {
				t.Errorf("%s granting %s: %v", c.name, perm, err)
			}
			if !c.ok && (!errors.Is(err, ErrNotPerson) || recs[0].Kind != RecordRefused) {
				t.Errorf("%s granting %s: refused as %v, records %v", c.name, perm, err, recs)
			}
			if c.ok && perm == "approvals.fail_open" && id == "" {
				t.Errorf("%s: a critical grant committed without confirmation", c.name)
			}
		}
	}
}

func TestElevatedNeedsTheTypedInstance(t *testing.T) {
	w := newWorld(t)
	in := w.input("autonomous")
	in.Typed = ""
	if _, _, err := w.grants.Grant(w.ctx, in, dev(w.cli)); !errors.Is(err, ErrConfirmation) {
		t.Errorf("untyped: %v", err)
	}
	in.Typed = "other"
	if _, _, err := w.grants.Grant(w.ctx, in, dev(w.cli)); !errors.Is(err, ErrConfirmation) {
		t.Errorf("mistyped: %v", err)
	}
	if err := w.use("autonomous"); !errors.Is(err, ErrNotGranted) {
		t.Errorf("used after refused grants: %v", err)
	}
	in.Typed, in.For = inst, time.Hour
	if _, _, err := w.grants.Grant(w.ctx, in, dev(w.cli)); err != nil {
		t.Fatal(err)
	}
	if recs, err := w.grants.Use(w.ctx, inst, w.gen, "autonomous", Target{}); err != nil || len(recs) != 0 {
		t.Errorf("elevated use: %v %v", recs, err)
	}
	w.now = w.now.Add(time.Hour)
	if err := w.use("autonomous"); !errors.Is(err, ErrExpired) {
		t.Errorf("after --for: %v", err)
	}
}

func TestGrantLifeIsTheTiers(t *testing.T) {
	w := newWorld(t)
	for name, c := range map[string]struct {
		perm      string
		life      time.Duration
		permanent bool
	}{
		"standard with an expiry":    {"api.read", time.Hour, false},
		"permanent standard":         {"api.read", 0, true},
		"permanent elevated":         {"autonomous", 0, true},
		"negative elevated life":     {"autonomous", -time.Hour, false},
		"sub-millisecond life":       {"autonomous", time.Microsecond, false},
		"critical permanent and for": {"approvals.fail_open", time.Hour, true},
		"critical beyond a day":      {"approvals.fail_open", 25 * time.Hour, false},
		"negative critical life":     {"approvals.fail_open", -time.Hour, false},
	} {
		in := w.input(c.perm)
		in.For, in.Permanent = c.life, c.permanent
		if _, _, err := w.grants.Grant(w.ctx, in, dev(w.cli)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	in := w.input("approvals.fail_open")
	in.For = criticalExpiry
	w.propose(in, dev(w.cli))
}

func TestWhoMayConfirmACriticalGrant(t *testing.T) {
	for _, d := range []string{"node command line", "desktop app", "permanent device"} {
		w := newWorld(t)
		by := map[string]Device{"node command line": w.cli, "desktop app": w.app, "permanent device": w.phone}[d]
		id := w.propose(w.input("approvals.fail_open"), dev(w.cli))
		if err := w.use("approvals.fail_open"); !errors.Is(err, ErrNotGranted) {
			t.Fatalf("proposal usable before confirmation: %v", err)
		}
		for name, no := range map[string]Device{"temporary": w.temporary, "lapsed": w.lapsed} {
			if _, err := w.grants.Confirm(w.ctx, Confirmation{Proposal: id, Typed: inst}, no); !errors.Is(err, ErrNotPerson) {
				t.Errorf("%s confirmed: %v", name, err)
			}
		}
		// Neither used the proposal up.
		if _, err := w.grants.Confirm(w.ctx, Confirmation{Proposal: id, Typed: inst}, by); err != nil {
			t.Fatalf("%s: %v", d, err)
		}
		recs, err := w.grants.Use(w.ctx, inst, w.gen, "approvals.fail_open", Target{})
		if err != nil || len(recs) != 1 || recs[0].Kind != RecordUsed {
			t.Fatalf("every use of a critical grant is audited: %v %v", recs, err)
		}
		if _, err := w.grants.Confirm(w.ctx, Confirmation{Proposal: id, Typed: inst}, by); !errors.Is(err, ErrNoProposal) {
			t.Errorf("proposal confirmed twice: %v", err)
		}
		w.now = w.now.Add(criticalExpiry)
		if err := w.use("approvals.fail_open"); !errors.Is(err, ErrExpired) {
			t.Errorf("critical grant outlived a day: %v", err)
		}
	}
}

func TestCriticalConfirmationNamesTheWholeProposal(t *testing.T) {
	w := newWorld(t)
	in := w.input("approvals.fail_open")
	in.Permanent = true
	id := w.propose(in, dev(w.cli))
	if _, err := w.grants.Confirm(w.ctx, Confirmation{Proposal: id, Typed: inst}, w.cli); !errors.Is(err, ErrConfirmation) {
		t.Errorf("permanence not typed again: %v", err)
	}
	if _, err := w.grants.Confirm(w.ctx, Confirmation{Proposal: id, Typed: inst, Permanent: true}, w.cli); !errors.Is(err, ErrNoProposal) {
		t.Errorf("a refused confirmation left its proposal: %v", err)
	}

	id = w.propose(w.input("approvals.fail_open"), dev(w.cli))
	if _, err := w.grants.Confirm(w.ctx, Confirmation{Proposal: id, Typed: inst, Permanent: true}, w.cli); !errors.Is(err, ErrConfirmation) {
		t.Errorf("permanence typed for a proposal that did not ask: %v", err)
	}

	id = w.propose(in, dev(w.cli))
	if _, err := w.grants.Confirm(w.ctx, Confirmation{Proposal: id, Typed: "other", Permanent: true}, w.cli); !errors.Is(err, ErrConfirmation) {
		t.Errorf("mistyped id: %v", err)
	}

	id = w.propose(in, dev(w.cli))
	w.reg.fresh = false
	if _, err := w.grants.Confirm(w.ctx, Confirmation{Proposal: id, Typed: inst, Permanent: true}, w.cli); !errors.Is(err, registrar.ErrUnavailable) {
		t.Errorf("confirmed on a Node that is not fresh: %v", err)
	}
	w.reg.fresh = true

	id = w.propose(in, dev(w.cli))
	w.install(NewGeneration(), "approvals.fail_open")
	if _, err := w.grants.Confirm(w.ctx, Confirmation{Proposal: id, Typed: inst, Permanent: true}, w.cli); !errors.Is(err, ErrStaleGeneration) {
		t.Errorf("confirmed for a generation re-installed since: %v", err)
	}

	w = newWorld(t)
	id = w.propose(w.input("approvals.fail_open"), dev(w.cli))
	w.now = w.now.Add(proposalLife)
	if _, err := w.grants.Confirm(w.ctx, Confirmation{Proposal: id, Typed: inst}, w.cli); !errors.Is(err, ErrNoProposal) {
		t.Errorf("confirmed at its deadline: %v", err)
	}

	w = newWorld(t)
	id = w.propose(w.input("approvals.fail_open"), dev(w.cli))
	w.install(w.gen, Request{Name: "approvals.fail_open", Constraints: map[string]json.RawMessage{"sessions": json.RawMessage(`["s"]`)}})
	if _, err := w.grants.Confirm(w.ctx, Confirmation{Proposal: id, Typed: inst}, w.cli); !errors.Is(err, ErrNotAsked) {
		t.Errorf("confirmed under constraints the proposal did not show: %v", err)
	}

	w = newWorld(t)
	in = w.input("approvals.fail_open")
	in.Permanent = true
	id = w.propose(in, dev(w.phone))
	if _, err := w.grants.Confirm(w.ctx, Confirmation{Proposal: id, Typed: inst, Permanent: true}, w.phone); err != nil {
		t.Fatal(err)
	}
	w.now = w.now.Add(365 * 24 * time.Hour)
	if err := w.use("approvals.fail_open"); err != nil {
		t.Errorf("permanent critical grant: %v", err)
	}
}

func TestProposalsAreBoundedAndUsedOnce(t *testing.T) {
	w := newWorld(t)
	first := w.propose(w.input("approvals.fail_open"), dev(w.cli))
	w.now = w.now.Add(time.Second)
	second := w.propose(w.input("approvals.fail_open"), dev(w.cli))
	for range maxProposals - 1 {
		w.propose(w.input("approvals.fail_open"), dev(w.cli))
	}
	if _, err := w.grants.Confirm(w.ctx, Confirmation{Proposal: first, Typed: inst}, w.cli); !errors.Is(err, ErrNoProposal) {
		t.Errorf("the oldest proposal outlived the bound: %v", err)
	}

	// Replayed at once from many devices, a proposal commits one grant.
	results := make(chan error, 8)
	for range cap(results) {
		go func() {
			_, err := w.grants.Confirm(w.ctx, Confirmation{Proposal: second, Typed: inst}, w.phone)
			results <- err
		}()
	}
	ok := 0
	for range cap(results) {
		if err := <-results; err == nil {
			ok++
		} else if !errors.Is(err, ErrNoProposal) {
			t.Errorf("replay: %v", err)
		}
	}
	if ok != 1 {
		t.Errorf("one proposal confirmed %d times", ok)
	}
}

func TestGrantsBelongToOneGeneration(t *testing.T) {
	w := newWorld(t)
	if err := w.grant(w.input("api.read")); err != nil {
		t.Fatal(err)
	}
	old := w.gen
	w.gen = NewGeneration()
	w.install(w.gen, "api.read")
	if _, err := w.grants.Use(w.ctx, inst, old, "api.read", Target{}); !errors.Is(err, ErrStaleGeneration) {
		t.Errorf("old generation used its grant: %v", err)
	}
	if err := w.use("api.read"); !errors.Is(err, ErrNotGranted) {
		t.Errorf("new generation inherited the old grant: %v", err)
	}
	in := w.input("api.read")
	in.Generation = old
	if _, _, err := w.grants.Grant(w.ctx, in, dev(w.cli)); !errors.Is(err, ErrStaleGeneration) {
		t.Errorf("granted to an ended generation: %v", err)
	}
}
