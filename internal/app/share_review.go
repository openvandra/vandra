package app

import (
	"context"
	"slices"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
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

func (a *App) finishReview(tx state.Tx, peer keywire.Peer, r *apppb.Review, allow bool) error {
	kind := apppb.AuditKind_AUDIT_KIND_REVIEW_REFUSED
	if allow {
		s, _, err := loadShare(tx, hexShare([16]byte(r.GetGuest().GetShare())))
		if err != nil {
			return err
		}
		if !liveShare(s, time.Now()) {
			return forbidden()
		}
		if err := a.sendGuest(tx, &apppb.SendMessage{SessionId: r.GetSession(), Text: r.GetText(), Attachments: r.GetAttachments()}, r.GetGuest()); err != nil {
			return err
		}
		kind = apppb.AuditKind_AUDIT_KIND_REVIEW_ALLOWED
	}
	if err := txDeleteReview(tx, r.GetId()); err != nil {
		return err
	}
	return a.auditEvent(tx, &apppb.AuditEvent{Kind: kind, Share: r.GetGuest().GetShare(), Session: r.GetSession(), Guest: r.GetGuest(), By: peer.Key[:]})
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
	if rev, ok, err := loadReview(c.Tx, m.GetRequestId()); err != nil {
		return err
	} else if ok {
		return a.finishReview(c.Tx, c.Peer, rev, m.GetAllow())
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
