package app

import (
	"bytes"
	"context"
	"encoding/hex"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
)

func (a *App) Accept(ctx context.Context, q keywire.AcceptRequest) ([]byte, error) {
	select {
	case a.shareAccept <- struct{}{}:
		defer func() { <-a.shareAccept }()
	default:
		return nil, keywire.ErrBusy
	}
	if bytes.Equal(q.Grant, exitGrantMarker) {
		return a.acceptExit(ctx, q)
	}
	// A Network's guest is named as its Network's owners named it, which
	// keywire verified; an anonymous one brings the name it typed.
	name := q.NetworkName
	if q.Grantee.Anonymous {
		if name = string(q.Data); !keywire.ValidName(name) {
			return nil, keywire.ErrRefused
		}
	}
	var token []byte
	var refusal error
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		s, r, err := loadShare(tx, hex.EncodeToString(q.Share[:]))
		reason := "unknown"
		if err == nil {
			switch {
			case s.GetState() == apppb.ShareState_SHARE_STATE_EXPIRED:
				reason = "expired"
			case s.GetState() == apppb.ShareState_SHARE_STATE_REVOKED:
				reason = "revoked"
			case r.Spent && !shareGrantee(s, q.Grantee):
				reason = "spent"
			case !bytes.Equal(r.InviteKey, q.InviteKey) || !bytes.Equal(r.Grant, q.Grant):
				reason = "forged"
			case q.Grantee.ID == ([32]byte{}):
				reason = "invalid"
			case s.GetExpiresMs() != 0 && time.Now().UnixMilli() >= s.GetExpiresMs():
				reason = "expired"
			case !r.Spent && time.Now().UnixMilli() >= s.GetRedeemByMs():
				reason = "expired"
			case r.Spent && !liveShare(s, time.Now()):
				reason = "expired"
			case a.ShareTokens == nil:
				reason = "unavailable"
			default:
				if r.Spent {
					token = bytes.Clone(r.Token)
					return nil
				}
				expires := millisTime(s.GetExpiresMs())
				token, err = a.ShareTokens.SignShare(q.Share, q.Grantee, r.Grant, expires)
				if err != nil {
					return err
				}
				if len(token) > state.DefaultLimits().MaxQueryArgs {
					return invalid("share token too large")
				}
				r.Spent, r.Token = true, token
				s.Anonymous = q.Grantee.Anonymous
				s.State, s.Grantee, s.GranteeName, s.AcceptedMs = apppb.ShareState_SHARE_STATE_ACTIVE, q.Grantee.ID[:], name, time.Now().UnixMilli()
				if err := saveShare(tx, s, r); err != nil {
					return err
				}
				return a.auditEvent(tx, &apppb.AuditEvent{Kind: apppb.AuditKind_AUDIT_KIND_INVITE_ACCEPTED, Share: q.Share[:], Session: s.GetSession(), Guest: attributedGuest(q.Share, q.Grantee, s.GetGranteeName(), q.Device)})
			}
		} else if _, ok := err.(*state.Rejection); !ok {
			return err
		}
		refusal = keywire.ErrRefused
		return a.auditEvent(tx, &apppb.AuditEvent{Kind: apppb.AuditKind_AUDIT_KIND_INVITE_REFUSED, Share: q.Share[:], Reason: reason, Guest: attributedGuest(q.Share, q.Grantee, name, q.Device)})
	})
	if err != nil {
		return nil, err
	}
	return token, refusal
}

func millisTime(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}

func (a *App) Admit(id [16]byte, grantee keywire.Grantee) ([]byte, time.Time, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), endTimeout)
	defer cancel()
	if a.isExitGrant(ctx, id) {
		return a.admitExit(id, grantee)
	}
	var grant []byte
	var expires time.Time
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		s, r, err := loadShare(tx, hex.EncodeToString(id[:]))
		if err != nil {
			return err
		}
		if !r.Spent || !liveShare(s, time.Now()) || !shareGrantee(s, grantee) {
			return forbidden()
		}
		grant, expires = bytes.Clone(r.Grant), millisTime(s.GetExpiresMs())
		return nil
	})
	if err != nil {
		_ = a.srv.Update(ctx, func(tx state.Tx) error {
			return a.auditEvent(tx, &apppb.AuditEvent{Kind: apppb.AuditKind_AUDIT_KIND_GUEST_REFUSED, Share: id[:], Guest: attributedGuest(id, grantee, "", keywire.Key{}), Reason: "not_active"})
		})
	}
	return grant, expires, err == nil
}

func (a *App) expireShares(ctx context.Context, now time.Time) error {
	var closed [][16]byte
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		list, err := ids(tx, shares)
		if err != nil {
			return err
		}
		for _, id := range list {
			s, r, err := loadShare(tx, id)
			if err != nil {
				return err
			}
			if s.GetState() != apppb.ShareState_SHARE_STATE_PENDING && s.GetState() != apppb.ShareState_SHARE_STATE_ACTIVE {
				continue
			}
			at := shareExpiry(s)
			if at == 0 || now.UnixMilli() < at {
				continue
			}
			s.State, s.EndedMs = apppb.ShareState_SHARE_STATE_EXPIRED, now.UnixMilli()
			if err := saveShare(tx, s, r); err != nil {
				return err
			}
			if err := a.auditEvent(tx, &apppb.AuditEvent{Kind: apppb.AuditKind_AUDIT_KIND_SHARE_EXPIRED, Share: s.GetId(), Session: s.GetSession()}); err != nil {
				return err
			}
			closed = append(closed, [16]byte(s.GetId()))
		}
		before, err := ids(tx, audit)
		if err != nil {
			return err
		}
		auditIDs, err := a.pruneAudit(tx, now)
		if err != nil {
			return err
		}
		if len(before) == len(auditIDs) {
			return nil
		}
		return saveIDs(tx, audit, auditIDs)
	})
	if err == nil {
		for _, id := range closed {
			a.closeGuests(id)
		}
	}
	return err
}

// guestNotice lets guests following a share see it end, as every request
// through it is already refused, before their connections close.
const guestNotice = 2 * time.Second

func (a *App) closeGuests(id [16]byte) {
	switch {
	case a.ShareTokens == nil:
	case a.guestNotice == 0:
		a.ShareTokens.CloseGuests(id)
	default:
		time.AfterFunc(a.guestNotice, func() { a.ShareTokens.CloseGuests(id) })
	}
}
