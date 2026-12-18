package plugin

import (
	"testing"

	"github.com/Bowl42/vandra/internal/apppb"
)

// A record the audit log could not tell apart would be written as
// unspecified.
func TestEveryRecordIsAuditedAsItsOwnKind(t *testing.T) {
	w := newWorld(t)
	id := w.propose(w.input("approvals.fail_open"), dev(w.cli))
	refused, _ := w.grants.Confirm(w.ctx, Confirmation{Proposal: id, Typed: inst}, w.temporary)
	granted, _ := w.grants.Confirm(w.ctx, Confirmation{Proposal: id, Typed: inst}, w.app)
	used, _ := w.grants.Use(w.ctx, inst, w.gen, "approvals.fail_open", Target{})
	_, revoked, _ := w.grants.Revoke(w.ctx, inst, w.gen, "approvals.fail_open", dev(w.cli))
	_, proposed, _ := w.grants.Grant(w.ctx, w.input("approvals.fail_open"), dev(w.cli))
	seen := map[apppb.AuditKind]bool{}
	for _, recs := range [][]Record{refused, granted, used, revoked, proposed} {
		if len(recs) == 0 {
			t.Fatal("an act left no record")
		}
		e := recs[0].Event()
		if e.GetKind() == apppb.AuditKind_AUDIT_KIND_UNSPECIFIED || seen[e.GetKind()] {
			t.Errorf("%s audited as %v", recs[0].Kind, e.GetKind())
		}
		seen[e.GetKind()] = true
		if p := e.GetPlugin(); p.GetInstance() != inst || p.GetPermission() != "approvals.fail_open" || len(p.GetGeneration()) != 16 {
			t.Errorf("%s: %v", recs[0].Kind, p)
		}
	}
}
