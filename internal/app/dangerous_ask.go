package app

import (
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
)

// approveItself answers r, if its session is at Dangerous and r asks
// whether the agent may use a tool in a turn of the Network's own, with
// the option that allows it once. It records the approval in the turn and
// the audit, and reports r opened and answered; open says r is stored,
// as one asked again after a restart is. Anything else is left to a
// person: nil.
func (o *output) approveItself(tx state.Tx, r *apppb.Request, open bool) (*apppb.Answer, error) {
	p := r.GetPermission()
	option := allowOption(p)
	if option == nil || o.t.record.GetGuest() != nil {
		return nil, nil
	}
	s, err := loadSession(tx, o.id)
	if isNotFound(err) {
		return nil, nil
	}
	if err != nil || s.GetPermission() != dangerous {
		return nil, err
	}
	if open {
		if err := tx.Delete(requests, r.GetId()); err != nil {
			return nil, err
		}
	} else if err := requestOpened(tx, s, r); err != nil {
		return nil, err
	}
	if err := requestClosed(tx, s, r, apppb.RequestOutcome_REQUEST_OUTCOME_ANSWERED); err != nil {
		return nil, err
	}
	if err := o.a.auditEvent(tx, &apppb.AuditEvent{Kind: apppb.AuditKind_AUDIT_KIND_AUTO_APPROVED, Session: o.id, Reason: truncate(p.GetTool(), 128)}); err != nil {
		return nil, err
	}
	if t := o.t.record; len(t.GetApproved()) < maxApproved {
		t.Approved = append(t.Approved, &apppb.AutoApproval{Call: r.GetCall(), Tool: truncate(p.GetTool(), maxTitle),
			Title: truncate(p.GetTitle(), maxTitle), Option: truncate(option.GetLabel(), maxTitle), AtMs: time.Now().UnixMilli()})
		if err := saveTurn(tx, o.id, t); err != nil {
			return nil, err
		}
	}
	return &apppb.Answer{OptionId: option.GetId()}, nil
}
