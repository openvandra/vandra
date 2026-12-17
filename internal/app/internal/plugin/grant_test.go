package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/registrar"
)

// stale is a registrar this Node holds too old a copy of.
type stale struct{ *registrar.Local }

func (stale) Fresh() bool { return false }

type world struct {
	t      *testing.T
	ctx    context.Context
	reg    registrar.Registrar
	grants *Grants
	now    time.Time
	gen    Generation
	// Devices of the Network, by role.
	cli, app, phone, temporary, lapsed Device
}

const inst = "approver"

func newWorld(t *testing.T) *world {
	w := &world{t: t, ctx: context.Background(), reg: registrar.NewLocal(), now: time.Unix(1_800_000_000, 0), gen: NewGeneration()}
	w.grants = &Grants{Registrar: w.reg, Now: func() time.Time { return w.now }}
	w.install(w.gen, "api.read", "autonomous", "approvals.fail_open", "approvals.allow_stale", "content.write")
	w.cli = Device{Key: "c1", Member: true}
	w.app = Device{Key: "a1", Member: true}
	w.phone = Device{Key: "d1", Member: true}
	w.temporary = Device{Key: "t1", Member: true, Temporary: true}
	w.lapsed = Device{Key: "x1"}
	return w
}

func (w *world) install(gen Generation, perms ...string) {
	in := Instance{ID: inst, Generation: gen}
	for _, p := range perms {
		in.Permissions = append(in.Permissions, Request{Name: p})
	}
	e, _ := w.reg.Get(w.ctx, instancePrefix+inst)
	b, _ := json.Marshal(in)
	if _, err := w.reg.Commit(w.ctx, instancePrefix+inst, e.Revision, b); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) input(perm string) GrantInput {
	return GrantInput{Instance: inst, Generation: w.gen, Permission: perm, Scope: Network, Typed: inst}
}

func dev(d Device) Caller { return Caller{Device: &d} }

// propose asks for a critical grant as by and answers its proposal.
func (w *world) propose(in GrantInput, by Caller) string {
	w.t.Helper()
	id, recs, err := w.grants.Grant(w.ctx, in, by)
	if err != nil || id == "" || recs[0].Kind != RecordProposed {
		w.t.Fatalf("propose: %q %v %v", id, recs, err)
	}
	return id
}

func (w *world) use(perm string) error {
	_, err := w.grants.Use(w.ctx, inst, w.gen, perm, Target{Node: "n1"})
	return err
}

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
	std := w.input("api.read")
	std.For = time.Hour
	if _, _, err := w.grants.Grant(w.ctx, std, dev(w.cli)); err == nil {
		t.Error("a standard grant took an expiry")
	}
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

	id = w.propose(in, dev(w.cli))
	if _, err := w.grants.Confirm(w.ctx, Confirmation{Proposal: id, Typed: "other", Permanent: true}, w.cli); !errors.Is(err, ErrConfirmation) {
		t.Errorf("mistyped id: %v", err)
	}

	id = w.propose(in, dev(w.cli))
	w.install(NewGeneration(), "approvals.fail_open")
	if _, err := w.grants.Confirm(w.ctx, Confirmation{Proposal: id, Typed: inst, Permanent: true}, w.cli); !errors.Is(err, ErrStaleGeneration) {
		t.Errorf("confirmed for a generation re-installed since: %v", err)
	}

	w = newWorld(t)
	id = w.propose(w.input("approvals.fail_open"), dev(w.cli))
	w.now = w.now.Add(proposalLife + time.Second)
	if _, err := w.grants.Confirm(w.ctx, Confirmation{Proposal: id, Typed: inst}, w.cli); !errors.Is(err, ErrNoProposal) {
		t.Errorf("expired proposal: %v", err)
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

func TestRevokeTakesEffectAtOnce(t *testing.T) {
	w := newWorld(t)
	if _, _, err := w.grants.Grant(w.ctx, w.input("api.read"), dev(w.cli)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.grants.Revoke(w.ctx, inst, w.gen, "api.read", dev(w.temporary)); !errors.Is(err, ErrNotPerson) {
		t.Errorf("temporary device revoked: %v", err)
	}
	n, _, err := w.grants.Revoke(w.ctx, inst, w.gen, "api.read", Caller{Token: "manage"})
	if err != nil {
		t.Fatalf("MANAGE token revoke: %v", err)
	}
	if err := w.use("api.read"); !errors.Is(err, ErrRevoked) {
		t.Fatalf("used after revoke: %v", err)
	}
	// A grant that did not see the revoke does not undo it.
	if _, _, err := w.grants.Grant(w.ctx, w.input("api.read"), dev(w.cli)); err != nil {
		t.Fatal(err)
	}
	if err := w.use("api.read"); !errors.Is(err, ErrRevoked) {
		t.Errorf("grant not naming the revoke overrode it: %v", err)
	}
	in := w.input("api.read")
	in.After = n
	if _, _, err := w.grants.Grant(w.ctx, in, dev(w.cli)); err != nil {
		t.Fatal(err)
	}
	if err := w.use("api.read"); err != nil {
		t.Errorf("grant naming the revoke: %v", err)
	}
	if _, _, err := w.grants.Revoke(w.ctx, inst, NewGeneration(), "api.read", dev(w.cli)); !errors.Is(err, ErrStaleGeneration) {
		t.Errorf("revoke of another generation: %v", err)
	}
}

func TestGrantsBelongToOneGeneration(t *testing.T) {
	w := newWorld(t)
	if _, _, err := w.grants.Grant(w.ctx, w.input("api.read"), dev(w.cli)); err != nil {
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

func TestGrantIsNeverWiderThanAsked(t *testing.T) {
	w := newWorld(t)
	for perm, want := range map[string]error{
		"api.control":   ErrNotAsked,
		"content.write": ErrNotOffered, // asked, but not offered
		"root":          ErrNotOffered,
	} {
		if _, _, err := w.grants.Grant(w.ctx, w.input(perm), dev(w.phone)); !errors.Is(err, want) {
			t.Errorf("%s: %v, want %v", perm, err, want)
		}
	}
	aged := w.input("approvals.allow_stale")
	if _, _, err := w.grants.Grant(w.ctx, aged, dev(w.phone)); err == nil {
		t.Error("allow_stale without max_age")
	}
	aged.MaxAge = 25 * time.Hour
	if _, _, err := w.grants.Grant(w.ctx, aged, dev(w.phone)); err == nil {
		t.Error("max_age over a day")
	}
	scoped := w.input("api.read")
	scoped.Scope = Scope{Kind: "project", ID: "/p"}
	if _, _, err := w.grants.Grant(w.ctx, scoped, dev(w.phone)); err != nil {
		t.Fatal(err)
	}
	if _, err := w.grants.Use(w.ctx, inst, w.gen, "api.read", Target{Project: "/q"}); !errors.Is(err, ErrOutOfScope) {
		t.Errorf("used outside its project: %v", err)
	}

	w.grants.Registrar = stale{w.reg.(*registrar.Local)}
	if _, _, err := w.grants.Grant(w.ctx, w.input("api.read"), dev(w.phone)); !errors.Is(err, registrar.ErrUnavailable) {
		t.Errorf("granted on a Node that is not fresh: %v", err)
	}
}
