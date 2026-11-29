package app

import (
	"context"
	"slices"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func loadReview(tx state.Tx, id string) (*apppb.Review, bool, error) {
	b, ok, err := tx.Get(reviews, id)
	if err != nil || !ok {
		return nil, ok, err
	}
	r := &apppb.Review{}
	err = proto.Unmarshal(b, r)
	return r, true, err
}
func (a *App) answerReview(_ context.Context, c state.Call) error {
	if !device(c.Peer) {
		return forbidden()
	}
	m := &apppb.AnswerReview{}
	if proto.Unmarshal(c.Payload, m) != nil {
		return invalid("malformed review answer")
	}
	r, ok, err := loadReview(c.Tx, m.GetId())
	if err != nil {
		return err
	}
	if !ok {
		return &state.Rejection{Code: "not_found", Message: "no waiting review"}
	}
	kind := apppb.AuditKind_AUDIT_KIND_REVIEW_REFUSED
	if m.GetAllow() {
		s, _, err := loadShare(c.Tx, hexShare([16]byte(r.GetGuest().GetShare())))
		if err != nil {
			return err
		}
		if !liveShare(s, time.Now()) {
			return forbidden()
		}
		if err := a.sendGuest(c.Tx, &apppb.SendMessage{SessionId: r.GetSession(), Text: r.GetText(), Attachments: r.GetAttachments()}, r.GetGuest()); err != nil {
			return err
		}
		kind = apppb.AuditKind_AUDIT_KIND_REVIEW_ALLOWED
	}
	if err := txDeleteReview(c.Tx, r.GetId()); err != nil {
		return err
	}
	return a.auditEvent(c.Tx, &apppb.AuditEvent{Kind: kind, Share: r.GetGuest().GetShare(), Session: r.GetSession(), Guest: r.GetGuest(), By: c.Peer.Key[:]})
}
func txDeleteReview(tx state.Tx, id string) error {
	list, err := ids(tx, reviews)
	if err != nil {
		return err
	}
	if err := tx.Delete(reviews, id); err != nil {
		return err
	}
	return saveIDs(tx, reviews, slices.DeleteFunc(list, func(v string) bool { return v == id }))
}

func (a *App) answerDeviceRequest(_ context.Context, c state.Call) error {
	if !device(c.Peer) {
		return forbidden()
	}
	m := &apppb.AnswerRequest{}
	if proto.Unmarshal(c.Payload, m) != nil {
		return invalid("malformed request answer")
	}
	r, ok, err := loadRequest(c.Tx, m.GetRequestId())
	if err != nil {
		return err
	}
	if err := a.answer(c.Tx, m); err != nil {
		return err
	}
	if !ok || r.GetGuest() == nil {
		return nil
	}
	return a.auditEvent(c.Tx, &apppb.AuditEvent{Kind: apppb.AuditKind_AUDIT_KIND_GUEST_ANSWERED, Share: r.GetGuest().GetShare(), Session: r.GetSessionId(), Guest: r.GetGuest(), By: c.Peer.Key[:]})
}
