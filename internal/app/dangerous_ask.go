package app

import (
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// approveItself answers r, if its session is at Dangerous and r asks
// whether the agent may use a tool in a turn of the Network's own, with
// the option that allows it once. It records the approval in the turn and
// the audit, and reports r opened and answered; open says r is stored,
// as one asked again after a restart is. Anything else is left to a
// person: nil.
func (o *output) approveItself(tx state.Tx, r *apppb.Request, open bool) (*apppb.Answer, error) {
	s, option, err := approvable(tx, o.id, o.t, r)
	if option == nil || err != nil {
		return nil, err
	}
	if open {
		if err := tx.Delete(requests, r.GetId()); err != nil {
			return nil, err
		}
	} else if err := requestOpened(tx, s, r, true); err != nil {
		return nil, err
	}
	return &apppb.Answer{OptionId: option.GetId()}, o.a.approved(tx, s, o.t, r, option)
}

// approvable is session id and the option the Node approves r with in t,
// if it is at Dangerous and r is the Node's to answer; no option if not.
func approvable(tx state.Tx, id string, t *turn, r *apppb.Request) (*apppb.Session, *apppb.Option, error) {
	option := allowOption(r.GetPermission())
	if option == nil || t.record.GetGuest() != nil {
		return nil, nil, nil
	}
	s, err := loadSession(tx, id)
	if isNotFound(err) {
		return nil, nil, nil
	}
	if err != nil || s.GetPermission() != dangerous {
		return nil, nil, err
	}
	return s, option, nil
}

// approved reports r, of s's turn t, answered with option by the Node,
// and records it in the turn and the audit.
func (a *App) approved(tx state.Tx, s *apppb.Session, t *turn, r *apppb.Request, option *apppb.Option) error {
	p := r.GetPermission()
	if err := requestClosed(tx, s, r, apppb.RequestOutcome_REQUEST_OUTCOME_ANSWERED, true); err != nil {
		return err
	}
	if err := a.auditEvent(tx, &apppb.AuditEvent{Kind: apppb.AuditKind_AUDIT_KIND_AUTO_APPROVED, Session: s.GetId(), Reason: truncate(p.GetTool(), 128)}); err != nil {
		return err
	}
	if rec := t.record; len(rec.GetApproved()) < maxApproved {
		rec.Approved = append(rec.Approved, &apppb.AutoApproval{Call: r.GetCall(), Tool: truncate(p.GetTool(), maxTitle),
			Title: truncate(p.GetTitle(), maxTitle), Option: truncate(option.GetLabel(), maxTitle), AtMs: time.Now().UnixMilli()})
		return t.saveRecord(tx, s.GetId())
	}
	return nil
}
