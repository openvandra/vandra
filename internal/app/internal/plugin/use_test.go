package plugin

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/registrar"
)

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
	for name, age := range map[string]time.Duration{"none": 0, "over a day": 25 * time.Hour, "sub-millisecond": time.Microsecond, "negative": -time.Hour} {
		aged := w.input("approvals.allow_stale")
		aged.MaxAge = age
		if _, _, err := w.grants.Grant(w.ctx, aged, dev(w.phone)); err == nil {
			t.Errorf("allow_stale with max_age %s", name)
		}
	}
	for _, s := range []Scope{{Kind: "machine"}, {Kind: "network", ID: "x"}, {Kind: "project"}, {Kind: "session"}} {
		in := w.input("api.read")
		in.Scope = s
		if _, _, err := w.grants.Grant(w.ctx, in, dev(w.phone)); err == nil {
			t.Errorf("scope %v accepted", s)
		}
	}

	w.reg.fresh = false
	if _, _, err := w.grants.Grant(w.ctx, w.input("api.read"), dev(w.phone)); !errors.Is(err, registrar.ErrUnavailable) {
		t.Errorf("granted on a Node that is not fresh: %v", err)
	}
}

func TestGrantReachesOnlyItsScope(t *testing.T) {
	w := newWorld(t)
	for _, s := range []Scope{{Kind: "node", ID: "n1"}, {Kind: "project", ID: "/p"}, {Kind: "session", ID: "s1"}} {
		in := w.input("api.read")
		in.Scope = s
		if err := w.grant(in); err != nil {
			t.Fatal(err)
		}
	}
	// Each scope is a grant of its own: the later did not replace the
	// earlier.
	for _, c := range []struct {
		target Target
		ok     bool
	}{
		{Target{Node: "n1"}, true},
		{Target{Node: "n2", Project: "/p"}, true},
		{Target{Node: "n2", Session: "s1"}, true},
		{Target{Node: "n2"}, false},
		{Target{Node: "n2", Project: "/q", Session: "s2"}, false},
	} {
		_, err := w.grants.Use(w.ctx, inst, w.gen, "api.read", c.target)
		if c.ok != (err == nil) || !c.ok && !errors.Is(err, ErrOutOfScope) {
			t.Errorf("%+v: %v", c.target, err)
		}
	}
}

// An update of the same generation changes what its manifest asks for;
// a grant is used only as the manifest asks now.
func TestUseFollowsTheCurrentManifest(t *testing.T) {
	w := newWorld(t)
	read := func(methods string) Request {
		return Request{Name: "api.read", Constraints: map[string]json.RawMessage{"methods": json.RawMessage(methods)}}
	}
	w.install(w.gen, read(`["session.list"]`), "autonomous")
	for _, perm := range []string{"api.read", "autonomous"} {
		if err := w.grant(w.input(perm)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.use("api.read"); err != nil {
		t.Fatal(err)
	}
	w.install(w.gen, read(`["session.list","session.read"]`))
	if err := w.use("api.read"); !errors.Is(err, ErrNotAsked) {
		t.Errorf("used under wider constraints than granted: %v", err)
	}
	if err := w.use("autonomous"); !errors.Is(err, ErrNotAsked) {
		t.Errorf("used a permission the manifest no longer asks for: %v", err)
	}
}

func TestStaleGrantIsBoundedByItsMaxAge(t *testing.T) {
	w := newWorld(t)
	if err := w.grant(w.input("approvals.allow_stale")); err != nil {
		t.Fatal(err)
	}
	w.reg.fresh = false
	for _, c := range []struct {
		age     time.Duration
		stamped bool
		want    error
	}{
		{30 * time.Minute, true, nil},
		{time.Hour + time.Millisecond, true, ErrTooStale},
		{0, false, ErrTooStale},
	} {
		w.reg.age, w.reg.stamped = c.age, c.stamped
		if err := w.use("approvals.allow_stale"); !errors.Is(err, c.want) && (c.want != nil || err != nil) {
			t.Errorf("stamp %s (%v): %v, want %v", c.age, c.stamped, err, c.want)
		}
	}
}

func TestEveryUseIsAuditedWhereThePermissionSays(t *testing.T) {
	w := newWorld(t)
	for _, perm := range []string{"calls.retry", "autonomous"} {
		if err := w.grant(w.input(perm)); err != nil {
			t.Fatal(err)
		}
	}
	if recs, err := w.grants.Use(w.ctx, inst, w.gen, "calls.retry", Target{}); err != nil || len(recs) != 1 || recs[0].Kind != RecordUsed {
		t.Errorf("calls.retry use: %v %v", recs, err)
	}
	if recs, err := w.grants.Use(w.ctx, inst, w.gen, "autonomous", Target{}); err != nil || len(recs) != 0 {
		t.Errorf("autonomous use: %v %v", recs, err)
	}
}
