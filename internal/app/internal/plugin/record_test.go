package plugin

import (
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

// A record the audit log could not tell apart would be written as
// unspecified; one without its confirmation and expiry could not say
// what was granted.
func TestEveryRecordIsAuditedAsItsOwnKind(t *testing.T) {
	w := newWorld(t)
	id := w.propose(w.input("approvals.fail_open"), dev(w.cli))
	refused, _ := w.grants.Confirm(w.ctx, Confirmation{Proposal: id, Typed: inst}, w.temporary)
	granted, _ := w.grants.Confirm(w.ctx, Confirmation{Proposal: id, Typed: inst}, w.app)
	used, _ := w.grants.Use(w.ctx, inst, w.gen, "approvals.fail_open", Target{})
	_, revoked, _ := w.grants.Revoke(w.ctx, inst, w.gen, "approvals.fail_open", Caller{Token: "t1"})
	_, proposed, _ := w.grants.Grant(w.ctx, w.input("approvals.fail_open"), dev(w.cli))
	seen := map[apppb.AuditKind]bool{}
	for _, recs := range [][]Record{refused, granted, used, revoked, proposed} {
		if len(recs) == 0 {
			t.Fatal("an act left no record")
		}
		e, err := recs[0].Event()
		if err != nil {
			t.Fatal(err)
		}
		if e.GetKind() == apppb.AuditKind_AUDIT_KIND_UNSPECIFIED || seen[e.GetKind()] {
			t.Errorf("%s audited as %v", recs[0].Kind, e.GetKind())
		}
		seen[e.GetKind()] = true
		if p := e.GetPlugin(); p.GetInstance() != inst || p.GetPermission() != "approvals.fail_open" || len(p.GetGeneration()) != 16 {
			t.Errorf("%s: %v", recs[0].Kind, p)
		}
	}
	g, _ := granted[0].Event()
	if g.GetPlugin().GetProposal() != id || g.GetPlugin().GetExpiresMs() != w.now.Add(criticalExpiry).UnixMilli() || len(g.GetBy()) != 1 {
		t.Errorf("grant record lost its confirmation: %v", g)
	}
	if r, _ := revoked[0].Event(); r.GetPlugin().GetToken() != "t1" || len(r.GetBy()) != 0 {
		t.Errorf("revoke by a token: %v", r)
	}

	w = newWorld(t)
	in := w.input("approvals.fail_open")
	in.Permanent = true
	id = w.propose(in, dev(w.cli))
	perm, _ := w.grants.Confirm(w.ctx, Confirmation{Proposal: id, Typed: inst, Permanent: true}, w.app)
	pe, _ := perm[0].Event()
	if p := pe.GetPlugin(); !p.GetPermanent() || p.GetExpiresMs() != 0 || p.GetProposal() != id {
		t.Errorf("permanent confirmation: %v", p)
	}
	for _, by := range []string{"not hex", "", "token:"} {
		if _, err := (Record{Kind: RecordGranted, By: by}).Event(); err == nil {
			t.Errorf("a record by %q was written", by)
		}
	}
}
