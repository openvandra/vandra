package plugin

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/registrar"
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
	list := Target{Asks: map[string]string{"methods": "session.list"}}
	if _, err := w.grants.Use(w.ctx, inst, w.gen, "api.read", list); err != nil {
		t.Fatal(err)
	}
	w.install(w.gen, read(`["session.list","session.read"]`))
	if _, err := w.grants.Use(w.ctx, inst, w.gen, "api.read", list); !errors.Is(err, ErrNotAsked) {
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
	for _, perm := range []string{"calls.retry", "commands.to_agent", "autonomous"} {
		if err := w.grant(w.input(perm)); err != nil {
			t.Fatal(err)
		}
	}
	for _, perm := range []string{"calls.retry", "commands.to_agent"} {
		if recs, err := w.grants.Use(w.ctx, inst, w.gen, perm, Target{}); err != nil || len(recs) != 1 || recs[0].Kind != RecordUsed {
			t.Errorf("%s use: %v %v", perm, recs, err)
		}
	}
	if recs, err := w.grants.Use(w.ctx, inst, w.gen, "autonomous", Target{}); err != nil || len(recs) != 0 {
		t.Errorf("autonomous use: %v %v", recs, err)
	}
}

func TestUseStaysWithinTheConstraints(t *testing.T) {
	w := newWorld(t)
	w.install(w.gen, Request{Name: "api.read", Constraints: map[string]json.RawMessage{"methods": json.RawMessage(`["session.list"]`)}})
	if err := w.grant(w.input("api.read")); err != nil {
		t.Fatal(err)
	}
	for asks, want := range map[string]error{"session.list": nil, "session.delete": ErrOutOfConstraint, "": ErrOutOfConstraint} {
		target := Target{}
		if asks != "" {
			target.Asks = map[string]string{"methods": asks}
		}
		if _, err := w.grants.Use(w.ctx, inst, w.gen, "api.read", target); !errors.Is(err, want) && (want != nil || err != nil) {
			t.Errorf("asking %q: %v, want %v", asks, err, want)
		}
	}

	// A list that does not decode, written past the manifest's check,
	// allows nothing rather than being skipped.
	w.install(w.gen, Request{Name: "api.read", Constraints: map[string]json.RawMessage{"methods": json.RawMessage(`["session.list",1]`)}})
	if err := w.grant(w.input("api.read")); err != nil {
		t.Fatal(err)
	}
	if _, err := w.grants.Use(w.ctx, inst, w.gen, "api.read", Target{Asks: map[string]string{"methods": "session.list"}}); !errors.Is(err, ErrOutOfConstraint) {
		t.Errorf("a malformed value list: %v", err)
	}
}

// A grant is only what its key says: another generation's grant written
// under this one's key grants nothing.
func TestUseRefusesAGrantUnderAnotherKey(t *testing.T) {
	w := newWorld(t)
	if err := w.grant(w.input("api.read")); err != nil {
		t.Fatal(err)
	}
	old, _ := w.reg.List(w.ctx, registrar.GrantPrefix(inst, w.gen.String()))
	w.gen = NewGeneration()
	w.install(w.gen, "api.read")
	e, _ := w.reg.Get(w.ctx, instancePrefix+inst)
	if _, err := w.reg.Commit(w.ctx, registrar.Command{Kind: registrar.KindGrant, Key: registrar.GrantPrefix(inst, w.gen.String()) + "api.read/network/",
		Value: old[0].Value, Instance: inst, Generation: w.gen.String(), IfRevision: e.Revision}); err != nil {
		t.Fatal(err)
	}
	if err := w.use("api.read"); !errors.Is(err, ErrNotGranted) {
		t.Errorf("the old generation's grant bytes granted: %v", err)
	}
}

// A grant checked against the manifest before an update of the same
// generation does not land after it, nor replace the grant made since.
func TestGrantCheckedAgainstAnOlderManifestDoesNotLand(t *testing.T) {
	w := newWorld(t)
	read := func(methods string) Request {
		return Request{Name: "api.read", Constraints: map[string]json.RawMessage{"methods": json.RawMessage(methods)}}
	}
	w.install(w.gen, read(`["session.list"]`))
	w.reg.pauseAfter(instancePrefix+inst, func() {
		w.install(w.gen, read(`["session.read"]`))
		if _, _, err := w.grants.Grant(w.ctx, w.input("api.read"), dev(w.phone)); err != nil {
			t.Error(err)
		}
	})
	if _, _, err := w.grants.Grant(w.ctx, w.input("api.read"), dev(w.cli)); !errors.Is(err, registrar.ErrStaleInstance) {
		t.Errorf("grant checked against the older manifest: %v", err)
	}
	if _, err := w.grants.Use(w.ctx, inst, w.gen, "api.read", Target{Asks: map[string]string{"methods": "session.read"}}); err != nil {
		t.Errorf("the newer grant: %v", err)
	}
	entries, _ := w.reg.List(w.ctx, registrar.GrantPrefix(inst, w.gen.String()))
	var gr Grant
	if len(entries) != 1 || json.Unmarshal(entries[0].Value, &gr) != nil || gr.GrantedBy != w.phone.Key {
		t.Errorf("the newer grant was replaced: %v", entries)
	}
}
