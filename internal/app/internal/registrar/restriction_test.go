package registrar

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/consensus"
)

func TestRecoveryPolicyBarrier(t *testing.T) {
	m := NewMachine(epoch1)
	apply := func(c Command) Result {
		i := m.Applied + 1
		return m.Apply(i, Proposal{Op: fmt.Sprint(i), Principal: "person", VerifiedDevice: "person", At: 100, Command: c})
	}
	inst := apply(instanceCmd(m, "x", "g"))
	grants := map[string]Revision{}
	for _, perm := range []string{"api.read", "content.read", "approvals.decide", "levels.raise"} {
		key := GrantPrefix("x", "g") + perm + "/all/"
		val := []byte(fmt.Sprintf(`{"permission":%q,"expires_ms":99}`, perm))
		if perm != "levels.raise" {
			val = []byte(fmt.Sprintf(`{"permission":%q}`, perm))
		}
		grants[key] = apply(Command{Kind: KindGrant, Instance: "x", Generation: "g", Key: key, Value: val, IfRevision: inst.Revision}).Revision
	}
	if err := m.Recover(consensus.Epoch{N: 2, Node: 1}, [32]byte{1}); err != nil {
		t.Fatal(err)
	}
	if apply(Command{Kind: KindPut, Key: "late", Value: []byte("value")}).Code != CodeReserved {
		t.Fatal("late put")
	}
	var err error
	m, err = DecodeMachine(m.Encode())
	if err != nil {
		t.Fatal(err)
	}
	mode := func(p string) GrantMode {
		k := GrantPrefix("x", "g") + p + "/all/"
		return m.GrantMode(k, grants[k], true)
	}
	if mode("api.read") != Denied || mode("approvals.decide") != NarrowOnly {
		t.Fatal("lost recovery fence")
	}
	confirm := func(key string) Result {
		b, err := json.Marshal(Confirmation{Epoch: m.Epoch, Document: m.DocumentDigest(), Permanent: true, MissingResolved: true, LossAccepted: true, Typed: "x", Expiry: 99})
		if err != nil {
			t.Fatal(err)
		}
		return apply(Command{Kind: KindConfirm, Key: key, Value: b, Instance: "x", Generation: "g", IfRevision: grants[key]})
	}
	if confirm("recovery").Code != CodeOK || mode("api.read") != Allowed || mode("content.read") != Denied || mode("approvals.decide") != NarrowOnly {
		t.Fatal("general confirmation")
	}
	if confirm("grant/x/g/levels.raise/all/").Code != CodeInvalid {
		t.Fatal("expired confirmation")
	}
	if confirm("grant/x/g/content.read/all/").Code != CodeOK || mode("content.read") != Allowed {
		t.Fatal("individual confirmation")
	}
	if err := m.Recover(consensus.Epoch{N: 3, Node: 1}, [32]byte{2}); err != nil || mode("content.read") != Denied {
		t.Fatal("second recovery")
	}
}

func restrictionProposal(t *testing.T, op string, record Restriction, e Evidence) Proposal {
	t.Helper()
	b, err := json.Marshal(Delta{Record: &record, Evidence: e})
	if err != nil {
		t.Fatal(err)
	}
	return Proposal{Op: op, Principal: "peer", At: 10, Command: Command{Kind: KindRestrict, Key: InstancePrefix + record.Instance, Instance: record.Instance, Generation: record.Generation, Value: b}}
}

func TestOverflowProofIndependentOfOrigin(t *testing.T) {
	m := NewMachine(epoch1)
	m.Apply(1, Proposal{Op: "install", Principal: "person", VerifiedDevice: "person", Command: instanceCmd(m, "x", "g")})
	r := Restriction{Instance: "x", Generation: "g", Origin: "one", Hi: 1, Effect: "revoke"}
	m.restrictions.Rows = map[string]Restriction{}
	for i := range MaxRestrictions {
		r.Permission = fmt.Sprint("perm", i)
		m.restrictions.Rows[r.key()] = r
	}
	r.Permission = "first"
	if got := m.Apply(2, restrictionProposal(t, "first", r, Evidence{})); got.Code != CodeOK {
		t.Fatal(got)
	}
	copy, err := DecodeMachine(m.Encode())
	if err != nil {
		t.Fatal(err)
	}
	for _, replica := range []*Machine{m, copy} {
		r.Permission = "second"
		second := restrictionProposal(t, "second", r, Evidence{})
		replica.Apply(3, second)
		second.Op = "retry"
		replica.Apply(4, second)
		isolate := r
		isolate.Effect = "isolate"
		isolate.PermissionHi = 1
		replica.Apply(5, restrictionProposal(t, "isolate", isolate, Evidence{}))
		c := replica.restrictions.Cells["x/g"]
		if c.Registrar == nil || c.Registrar.Permission != "first" || c.Origins["one"] != isolate || replica.Get("instance/x").Revision.Index != 2 {
			t.Fatal(c)
		}
	}
	if m.Hash() != copy.Hash() {
		t.Fatal("divergent replicas")
	}
}

func TestStickyRetirementCapacityAndReplay(t *testing.T) {
	m := NewMachine(epoch1)
	m.Apply(1, Proposal{Op: "install", Principal: "person", VerifiedDevice: "person", Command: instanceCmd(m, "x", "g")})
	r := Restriction{Instance: "x", Generation: "g", Origin: "one", Hi: 2, Effect: "isolate"}
	for i := 1; i <= 8; i++ {
		id := fmt.Sprint(i)
		m.Apply(uint64(i+1), restrictionProposal(t, id, r, Evidence{Ended: []string{id}}))
	}
	cell := m.restrictions.Cells["x/g"]
	if !cell.Overflow {
		t.Fatal("missing overflow")
	}
	next := instanceCmd(m, "x", "k")
	r.Hi = 1
	m.Apply(10, restrictionProposal(t, "late", r, Evidence{Ended: []string{"9"}}))
	if got := m.Apply(11, Proposal{Op: "stale", Principal: "person", VerifiedDevice: "person", Command: next}); got.Code != CodeReserved {
		t.Fatal(got)
	}
	m.restrictions.Retired = map[string]bool{}
	for i := range MaxRetired - 1 {
		m.restrictions.Retired[fmt.Sprint("other/", i)] = true
	}
	branch := m.Restrictions()
	if branch.MergeRetired(map[string]bool{"x/g": true, "y/g": true}) != CodeFull || len(branch.Retired) != MaxRetired-1 || !branch.Cells["x/g"].Overflow {
		t.Fatal("partial sibling merge")
	}
	if branch.MergeRetired(map[string]bool{"x/g": true}) != CodeOK || !branch.Blocked("x", "g") {
		t.Fatal("exact fit failed")
	}
	a := Retirement{Old: "g", Cell: cell.Digest(), Epoch: epoch1, Permanent: true, AllEvidence: true, Instance: next.Value, Ended: append(cell.Ended, "g")}
	b, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	next.Kind, next.Value = KindRetire, b
	p := Proposal{Op: "retire", Principal: "person", VerifiedDevice: "person", Command: next}
	m.restrictions.Retired["extra/g"] = true
	if got := m.Apply(12, p); got.Code != CodeFull || m.active["x"] != "g" {
		t.Fatal(got)
	}
	delete(m.restrictions.Retired, "extra/g")
	p.Op = "exact"
	res := m.Apply(13, p)
	if res.Code != CodeOK {
		t.Fatal(res)
	}
	store := rows{}
	if err := m.Save(store); err != nil {
		t.Fatal(err)
	}
	loaded, ok, err := LoadMachine(store)
	if err != nil || !ok {
		t.Fatal(err)
	}
	if loaded.Apply(14, p) != res || loaded.Get("instance/x").Revision.Index != 13 || loaded.active["x"] != "k" || !loaded.restrictions.Retired["x/g"] {
		t.Fatal("retirement replay changed state")
	}
}

func TestIsolationCapacityAndGenerationHistory(t *testing.T) {
	m := NewMachine(epoch1)
	m.Apply(1, Proposal{Op: "install", Principal: "person", VerifiedDevice: "person", Command: instanceCmd(m, "x", "g")})
	for i := range MaxCells {
		instance := fmt.Sprintf("node%d", i)
		if i == 0 {
			instance = "x"
		}
		r := Restriction{Instance: instance, Generation: "g", Origin: "source", Effect: "isolate", Hi: 1}
		if got := m.restrictions.MergeIsolation(instance, "g", Evidence{Ended: []string{"conflict"}}, &r); got != CodeOK {
			t.Fatal(got)
		}
	}
	extra := Restriction{Instance: "extra", Generation: "g", Origin: "source", Effect: "isolate", Hi: 1}
	if got := m.restrictions.Hold(extra); got != CodeFull {
		t.Fatal(got)
	}
	result := m.Apply(2, Proposal{Op: "replace", Principal: "person", VerifiedDevice: "person", Command: instanceCmd(m, "x", "fresh")})
	if result.Err() != nil || m.restrictions.Hold(extra) != CodeOK {
		t.Fatal(result)
	}
	restored, err := DecodeMachine(m.Encode())
	if err != nil || restored.Hash() != m.Hash() {
		t.Fatal(err)
	}
	if ids := restored.ended["x"]; len(ids) != 2 || ids[0] != "conflict" || ids[1] != "g" {
		t.Fatal(ids)
	}
	if restored.Apply(3, Proposal{Op: "revive", Principal: "person", VerifiedDevice: "person", Command: instanceCmd(restored, "x", "g")}).Code != CodeStaleGen {
		t.Fatal("revived ended generation")
	}
	var overlay Restrictions
	if err = restored.History().Compare(History{Active: map[string]string{"x": "g"}}, 1, &overlay); err != nil || overlay.Blocked("x", "fresh") {
		t.Fatal(err)
	}
	if err = restored.History().Compare(History{Active: map[string]string{"x": "other"}}, 1, &overlay); err != nil || !overlay.Blocked("x", "fresh") {
		t.Fatal(err)
	}
	b := overlay.Encode()
	for _, bad := range [][]byte{b[:len(b)-1], append(b, 0), {255, 255}} {
		if _, err := DecodeRestrictions(bad); err == nil {
			t.Fatal("accepted corrupt evidence")
		}
	}
}

func TestRecoveryDisableCoverage(t *testing.T) {
	m := NewMachine(epoch1)
	m.Apply(1, Proposal{Op: "install", Principal: "person", VerifiedDevice: "person", Command: instanceCmd(m, "x", "g")})
	r := Restriction{Instance: "x", Generation: "g", Effect: "disable", Origin: "peer", Hi: 1}
	m.Apply(2, restrictionProposal(t, "disable", r, Evidence{}))
	enabled := instanceCmd(m, "x", "g")
	enabled.Value = []byte(`{"id":"x","generation":"g","enabled_after":{"peer":2}}`)
	if m.Apply(3, Proposal{Op: "future", Principal: "person", VerifiedDevice: "person", Command: enabled}).Code != CodeInvalid {
		t.Fatal("future disable covered")
	}
	enabled.Value = []byte(`{"id":"x","generation":"g","enabled_after":{"peer":1}}`)
	if m.Apply(4, Proposal{Op: "enable", Principal: "person", VerifiedDevice: "person", Command: enabled}).Err() != nil || m.Restricted(Restrictions{}, "x", "g", "", nil) {
		t.Fatal("failed to cover known disable")
	}
	r.Hi++
	m.Apply(5, restrictionProposal(t, "again", r, Evidence{}))
	if !m.Restricted(Restrictions{}, "x", "g", "", nil) {
		t.Fatal("later disable lost")
	}
}

func TestOriginsSharedAcrossCellsAndRows(t *testing.T) {
	var s Restrictions
	r := Restriction{Instance: "x", Generation: "g", Effect: "revoke", Permission: "api.read", Hi: 1}
	for i := range MaxOrigins {
		r.Origin = fmt.Sprint(i)
		if code := s.Hold(r); code != CodeOK {
			t.Fatal(code)
		}
	}
	r.Effect = "isolate"
	r.Permission = ""
	r.Origin = "new"
	if s.Hold(r) != CodeFull || len(s.Cells) != 0 {
		t.Fatal("unreserved origin")
	}
	r.Origin = "0"
	if s.Hold(r) != CodeOK {
		t.Fatal("existing origin refused")
	}
}

func TestResentRevokeAfterRegistrarFills(t *testing.T) {
	m := NewMachine(epoch1)
	apply := func(c Command) Result {
		index := m.Applied + 1
		res := m.Apply(index, Proposal{Principal: "person", VerifiedDevice: "person", Op: fmt.Sprint(index), Command: c})
		if res.Err() != nil {
			t.Fatal(res)
		}
		return res
	}
	initial := apply(instanceCmd(m, "x", "g"))
	grant := Command{Kind: KindGrant, Instance: "x", Generation: "g", IfRevision: initial.Revision, Value: []byte(`{"permission":"api.read"}`)}
	prefix := GrantPrefix("x", "g") + "api.read/"
	for _, scope := range []string{"all/", "project/one"} {
		grant.Key = prefix + scope
		apply(grant)
	}
	record := Restriction{Instance: "x", Generation: "g", Effect: "revoke", Permission: "api.read", Origin: "peer", Hi: 1}
	var peer Restrictions
	if peer.Hold(record) != CodeOK {
		t.Fatal("origin refused")
	}
	cmd := restrictionProposal(t, "offline", record, Evidence{}).Command
	cmd.IfRevision = initial.Revision
	drift := apply(instanceCmd(m, "x", "g"))
	for i := range MaxOrdinary {
		other := record
		other.Permission = fmt.Sprint("other", i)
		if m.restrictions.Hold(other) != CodeOK {
			t.Fatal(i)
		}
	}
	ended := apply(cmd)
	if len(m.List(prefix)) != 0 || ended.Revision.Index <= drift.Revision.Index || m.restrictions.Watermark(record) != 1 {
		t.Fatal("missing all-scope end", ended)
	}
	restored, err := DecodeMachine(m.Encode())
	if err != nil {
		t.Fatal(err)
	}
	m = restored
	grant.IfRevision = ended.Revision
	grant.Value = []byte(`{"permission":"api.read","after":{"peer":1}}`)
	fresh := apply(grant)
	if apply(cmd).Revision != ended.Revision || m.Get(grant.Key).Revision != fresh.Revision {
		t.Fatal("replay revoked reviewed grant")
	}
	record.Hi++
	apply(restrictionProposal(t, "again", record, Evidence{}).Command)
	if len(m.List(prefix)) != 0 {
		t.Fatal("advancing revoke left grant")
	}
}

func TestRestrictionRejectionRetries(t *testing.T) {
	m := NewMachine(epoch1)
	r := Restriction{Instance: "x", Generation: "g", Effect: "revoke", Permission: "api.read", Origin: "1", Hi: 1}
	b, _ := json.Marshal(Delta{Record: &r})
	p := Proposal{Op: "retry", Principal: "1", At: 1, Command: Command{Kind: KindRestrict, Instance: "x", Generation: "g", Key: InstancePrefix + "x", Value: b}}
	if got := m.Apply(1, p); got.Code != CodeStaleGen {
		t.Fatal(got)
	}
	m.Apply(2, Proposal{Op: "install", Principal: "1", At: 2, Command: instanceCmd(m, "x", "g")})
	if got := m.Apply(3, p); got.Code != CodeOK {
		t.Fatal(got)
	}
	p.Op = "forged"
	p.Command.Value, _ = json.Marshal(Delta{Retired: true})
	if got := m.Apply(4, p); got.Code != CodeInvalid || m.restrictions.Blocked("x", "g") {
		t.Fatal(got)
	}
}

func TestRecoveryWireBudget(t *testing.T) {
	if _, err := DecodeMachine(make([]byte, (16<<20)+1)); err != ErrFull {
		t.Fatal(err)
	}
	m := NewMachine(epoch1)
	m.recovery = &Recovery{Suspended: map[string]Revision{string(make([]byte, 400000)): {Index: 1}}}
	if got := m.Apply(1, Proposal{Op: "install", Principal: "1", Command: instanceCmd(m, "x", "g")}); got.Code != CodeFull || m.ActiveGeneration("x", "g") || len(m.Encode()) != 0 {
		t.Fatal(got)
	}
}

func TestRecoveryInheritedInvitation(t *testing.T) {
	m := NewMachine(epoch1)
	one := consensus.Member{ID: 1, Raft: 11, Role: consensus.Voter}
	two := consensus.Member{ID: 2, Raft: 12, Role: consensus.Learner}
	previous := []consensus.Member{one, two}
	for i := uint64(2); i <= 3; i++ {
		if err := m.Recover(consensus.Epoch{N: i, Node: 1}, [32]byte{}); err != nil {
			t.Fatal(err)
		}
		if err := m.BeginMembership(previous, []consensus.Member{one}); err != nil {
			t.Fatal(err)
		}
		previous = []consensus.Member{one}
	}
	if v, ok := m.Invitation(2); !ok || v.Raft != 0 || v.Removed != (Revision{}) {
		t.Fatal(v)
	}
	two.Raft = 22
	if err := m.CommitMembership(5, []consensus.Member{one, two}); err != nil {
		t.Fatal(err)
	}
	if err := m.CommitMembership(6, previous); err != nil {
		t.Fatal(err)
	}
	m.Skip(6)
	restored, err := DecodeMachine(m.Encode())
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := restored.Invitation(2); !ok || v.Removed.Index != 6 || v.Raft != 22 {
		t.Fatal(v)
	}
}

func TestRecoveryRetryFullAndPermanentCaller(t *testing.T) {
	m := NewMachine(epoch1)
	r := Restriction{Instance: "x", Generation: "g", Effect: "isolate", Origin: "1", Hi: 1}
	for i := range MaxCells {
		r.Generation = fmt.Sprint(i)
		if m.restrictions.Hold(r) != CodeOK {
			t.Fatal(i)
		}
	}
	r.Generation = "g"
	p := restrictionProposal(t, "full", r, Evidence{})
	if got := m.Apply(1, p); got.Code != CodeFull {
		t.Fatal(got)
	}
	delete(m.restrictions.Cells, "x/0")
	if got := m.Apply(2, p); got.Code != CodeOK {
		t.Fatal(got)
	}
	if err := m.Recover(consensus.Epoch{N: 2, Node: 1}, [32]byte{1}); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(Confirmation{Epoch: m.Epoch, Document: m.DocumentDigest(), Permanent: true, MissingResolved: true, LossAccepted: true})
	forged := Proposal{Principal: "guest", VerifiedDevice: "person", Op: "review", Command: Command{Kind: KindConfirm, Key: "recovery", Value: b}}
	if got := m.Apply(3, forged); got.Code != CodeInvalid || !m.Recovering() {
		t.Fatal(got)
	}
}

func TestRecoveryRetiredPurge(t *testing.T) {
	m := NewMachine(epoch1)
	held := Restrictions{Retired: map[string]bool{"x/g": true}}
	if m.CoversRetirements(held) {
		t.Fatal("accepted winner without tombstone")
	}
	m.restrictions.Retired = map[string]bool{"x/g": true}
	if !m.CoversRetirements(held) {
		t.Fatal("missing replicated tombstone")
	}
	r := Restriction{Instance: "x", Generation: "g", Origin: "peer", Effect: "purge", Hi: 1}
	if got := m.Apply(1, restrictionProposal(t, "old-purge", r, Evidence{})); got.Err() != nil {
		t.Fatal(got)
	}
	h := m.Restrictions()
	m.PruneEnded(&h)
	if h.Watermark(r) != 1 {
		t.Fatal("lost pending purge")
	}
	r.Hi++
	if h.Hold(r) != CodeOK || m.FoldRestrictions(h) != nil || m.Restrictions().Watermark(r) != 2 {
		t.Fatal("purge did not advance")
	}
}

func TestRestrictionOrdinaryTargets(t *testing.T) {
	var s Restrictions
	r := Restriction{Instance: "x", Generation: "g", Origin: "one", Hi: 1, Effect: "revoke"}
	for i := range MaxOrdinary - 1 {
		r.Permission = fmt.Sprint(i)
		if s.Hold(r) != CodeOK {
			t.Fatal(i)
		}
	}
	r.Origin = "two"
	if s.Hold(r) != CodeOK {
		t.Fatal("second origin")
	}
	r.Permission = "last"
	if NeedsEnd(r, s) || s.Hold(r) != CodeOK {
		t.Fatal("origin consumed ordinary slot")
	}
	r.Permission = "fallback"
	r.End = NeedsEnd(r, s)
	if !r.End || s.Hold(r) != CodeOK {
		t.Fatal("missing fallback")
	}
	r.End = false
	r.Hi++
	r.Permission = "last"
	if NeedsEnd(r, s) {
		t.Fatal("advancing ordinary key escalated")
	}
}

func TestRestrictionCellEnd(t *testing.T) {
	m := NewMachine(epoch1)
	rev := m.Apply(1, Proposal{Op: "install", Principal: "person", Command: instanceCmd(m, "x", "g")}).Revision
	key := GrantPrefix("x", "g") + "read/all/"
	m.write(rev, key, []byte(`{}`))
	r := Restriction{Instance: "x", Generation: "g", Origin: "one", Hi: 1, Effect: "isolate", Permission: "read", PermissionHi: 1}
	for _, op := range []string{"end", "repeat"} {
		if got := m.Apply(m.Applied+1, restrictionProposal(t, op, r, Evidence{})); got.Revision.Index != 2 || m.Get(key).Value != nil {
			t.Fatal(got)
		}
	}
}

func TestRecoveryMembershipPreflight(t *testing.T) {
	m := NewMachine(epoch1)
	m.recovery = &Recovery{Invitations: map[uint64]Invitation{}}
	for id := uint64(1); id <= 256; id++ {
		m.recovery.Invitations[id] = Invitation{Raft: id, Removed: Revision{Epoch: epoch1, Index: 1}}
	}
	if err := m.AppliedView().CommitMembership(2, []consensus.Member{{ID: 257, Raft: 258, Role: consensus.Learner}}); err != ErrFull {
		t.Fatal(err)
	}
	if _, ok := m.Invitation(257); ok || !m.fitsWire() {
		t.Fatal("preflight mutated live state")
	}
}

func TestRecoveryRotatedPurge(t *testing.T) {
	m := NewMachine(epoch1)
	for i := range 10 {
		g := fmt.Sprint(i)
		if got := m.Apply(m.Applied+1, Proposal{Principal: "person", Op: "replace" + g, Command: instanceCmd(m, "x", g)}); got.Err() != nil {
			t.Fatal(got)
		}
	}
	if m.Ended("x", "0") {
		t.Fatal("history did not rotate")
	}
	before := m.Get("instance/x").Revision
	r := Restriction{Instance: "x", Generation: "0", Origin: "peer", Effect: "purge", Hi: 1}
	if got := m.Apply(m.Applied+1, restrictionProposal(t, "delayed", r, Evidence{})); got.Err() != nil {
		t.Fatal(got)
	}
	restored, err := DecodeMachine(m.Encode())
	if err != nil || restored.Restrictions().Watermark(r) != 1 || restored.Get("instance/x").Revision != before {
		t.Fatal("lost purge or changed replacement", err)
	}
}

func TestRecoveryOrdinaryUnion(t *testing.T) {
	m := NewMachine(epoch1)
	m.Apply(1, Proposal{Principal: "person", Op: "install", Command: instanceCmd(m, "x", "g")})
	m.Skip(2)
	var sides [2]Restrictions
	for i := range 6000 {
		r := Restriction{Instance: "x", Generation: "g", Origin: fmt.Sprint(i / 3000), Effect: "revoke", Permission: fmt.Sprintf("p%04d", i), Hi: 1}
		if sides[i/3000].Hold(r) != CodeOK {
			t.Fatal(i)
		}
	}
	key := GrantPrefix("x", "g") + "p5999/all/"
	m.write(Revision{Epoch: epoch1, Index: 1}, key, []byte(`{"permission":"p5999"}`))
	if sides[1].Merge(sides[0]) != CodeOK || m.FoldRestrictions(sides[1]) != nil {
		t.Fatal("fold")
	}
	ordinary := 0
	for _, r := range m.restrictions.Rows {
		if !r.End {
			ordinary++
		}
	}
	if ordinary != MaxOrdinary || m.Get(key).Value != nil || m.Get("instance/x").Revision.Index != 2 {
		t.Fatal(ordinary, m.Get(key))
	}
}

func TestRecoveryHistoryRefinesIsolation(t *testing.T) {
	proof := Restriction{Instance: "x", Generation: "g", Origin: "a", Effect: "isolate", Hi: 1, Permission: "read", PermissionHi: 3}
	winner := History{Active: map[string]string{"x": "g"}}
	other := History{Active: map[string]string{"x": "other"}}
	for _, first := range []bool{true, false} {
		var h Restrictions
		if first && h.Hold(proof) != CodeOK {
			t.Fatal("proof")
		}
		if err := winner.Compare(other, 10, &h); err != nil {
			t.Fatal(err)
		}
		if h.Hold(proof) != CodeOK {
			t.Fatal("join")
		}
		cell := h.Cells["x/g"]
		if cell.Origins["a"] != proof || len(cell.Ended) != 1 {
			t.Fatal(cell)
		}
	}
}

func TestRecoveryFoldPreservesReviewedRegrant(t *testing.T) {
	m := NewMachine(epoch1)
	m.Apply(1, Proposal{Principal: "owner", Op: "install", Command: instanceCmd(m, "x", "g")})
	r := Restriction{Instance: "x", Generation: "g", Origin: "one", Hi: 1, Effect: "revoke", Permission: "z"}
	for i := range MaxOrdinary {
		if m.restrictions.Hold(r) != CodeOK {
			t.Fatal(i)
		}
		r.Permission = fmt.Sprintf("p%d", i)
	}
	key := GrantPrefix("x", "g") + "z/all/"
	m.write(Revision{Epoch: epoch1, Index: 2}, key, []byte(`{"permission":"z","after":{"one":1}}`))
	m.Skip(3)
	var h Restrictions
	r.Permission = "a"
	if h.Hold(r) != CodeOK || m.FoldRestrictions(h) != nil || !m.restrictions.Rows[r.key()].End || m.Get(key).Value == nil {
		t.Fatal("new target displaced reviewed grant")
	}
	r.Permission = "z"
	r.End = true
	if h.Hold(r) != CodeOK || m.FoldRestrictions(h) != nil || m.Get(key).Value == nil {
		t.Fatal("equal watermark deleted reviewed grant")
	}
	r.Hi++
	if h.Hold(r) != CodeOK || m.FoldRestrictions(h) != nil || m.Get(key).Value != nil {
		t.Fatal("newer end lost")
	}
}

// A survivor may hold a sticky history overflow for a generation this
// machine ended ordinarily. Its bounded ended list later forgets that
// generation, so only a permanent tombstone may reclaim the cell.
func TestFoldKeepsStickyOverflowOfEndedGeneration(t *testing.T) {
	m := NewMachine(epoch1)
	install := func(i uint64, op, g string) Result {
		return m.Apply(i, Proposal{Op: op, Principal: "person", VerifiedDevice: "person", Command: instanceCmd(m, "x", g)})
	}
	if install(1, "g", "g").Err() != nil || install(2, "k", "k").Err() != nil {
		t.Fatal("seed history")
	}
	var held Restrictions
	r := Restriction{Instance: "x", Generation: "g", Origin: "one", Effect: "isolate", Hi: 1}
	if held.MergeIsolation("x", "g", Evidence{Overflow: true, Ended: []string{"1", "2", "3", "4", "5", "6", "7"}}, &r) != CodeOK {
		t.Fatal("seed overflow")
	}
	if err := m.FoldRestrictions(held); err != nil || !m.restrictions.Cells["x/g"].Overflow {
		t.Fatal("fold dropped sticky overflow", err)
	}
	for i := range 8 {
		g := fmt.Sprint("k", i)
		if got := install(uint64(i+3), g, g); got.Err() != nil {
			t.Fatal(g, got)
		}
	}
	if m.Ended("x", "g") || !m.restrictions.Cells["x/g"].Overflow {
		t.Fatal("ordinary history still covers g")
	}
	if got := install(11, "revive", "g"); got.Code != CodeReserved {
		t.Fatal("overflowed generation returned", got)
	}
}

// A forced fold kept an overflowed g that k had already replaced. A later
// recovery or a local retirement with a permanent tombstone for g must
// converge on that tombstone instead of conflicting with the cell.
func TestTombstoneClearsInactiveOverflow(t *testing.T) {
	inactive := func() *Machine {
		m := NewMachine(epoch1)
		for i, g := range []string{"g", "k"} {
			if got := m.Apply(uint64(i+1), Proposal{Op: g, Principal: "person", VerifiedDevice: "person", Command: instanceCmd(m, "x", g)}); got.Err() != nil {
				t.Fatal(got)
			}
		}
		var held Restrictions
		r := Restriction{Instance: "x", Generation: "g", Origin: "one", Effect: "isolate", Hi: 1}
		if held.MergeIsolation("x", "g", Evidence{Overflow: true, Ended: []string{"1", "2", "3", "4", "5", "6", "7"}}, &r) != CodeOK || m.FoldRestrictions(held) != nil {
			t.Fatal("seed inactive overflow")
		}
		return m
	}
	m := inactive()
	if err := m.FoldRestrictions(Restrictions{Retired: map[string]bool{"x/g": true}}); err != nil {
		t.Fatal("survivor tombstone conflicted with inactive overflow", err)
	}
	if _, ok := m.restrictions.Cells["x/g"]; ok || !m.restrictions.Retired["x/g"] || m.active["x"] != "k" {
		t.Fatal("tombstone did not replace the cell")
	}
	if got := m.Apply(3, Proposal{Op: "revive", Principal: "person", VerifiedDevice: "person", Command: instanceCmd(m, "x", "g")}); got.Code != CodeReserved {
		t.Fatal("revived a retired generation", got)
	}

	m = inactive()
	cell := m.restrictions.Cells["x/g"]
	a := Retirement{Old: "g", Cell: cell.Digest(), Epoch: epoch1, Permanent: true, AllEvidence: true, Instance: m.entries["instance/x"].Value, Ended: append(slices.Clone(cell.Ended), "g")}
	b, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	cmd := Command{Kind: KindRetire, Instance: "x", Generation: "k", Key: "instance/x", IfRevision: m.Get("instance/x").Revision, Value: b}
	if got := m.Apply(3, Proposal{Op: "retire", Principal: "person", VerifiedDevice: "person", Command: cmd}); got.Err() != nil {
		t.Fatal("local retirement of an inactive overflow", got)
	}
	if _, ok := m.restrictions.Cells["x/g"]; ok || !m.restrictions.Retired["x/g"] || m.active["x"] != "k" {
		t.Fatal("local retirement did not replace the cell")
	}
}
