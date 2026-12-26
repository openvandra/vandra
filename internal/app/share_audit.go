package app

import (
	"context"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// GuestRefused is a state.Options.OnRefused: it records a refused guest
// request. It observes every role, records only guests, and must not
// block, so it records in the background.
func (a *App) GuestRefused(peer keywire.Peer, _, code string, reason error) {
	if peer.Guest == nil {
		return
	}
	msg := code
	if reason != nil {
		msg = reason.Error()
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), endTimeout)
		defer cancel()
		_ = a.RefuseGuest(ctx, peer, "", msg)
	}()
}

// RefuseGuest records the guests keywire refused, before the state serves them.
func (a *App) RefuseGuest(ctx context.Context, peer keywire.Peer, path, reason string) error {
	if peer.Guest == nil {
		return nil
	}
	return a.srv.Update(ctx, func(tx state.Tx) error {
		event := &apppb.AuditEvent{Kind: apppb.AuditKind_AUDIT_KIND_GUEST_REFUSED, Share: peer.Guest.Share[:], Guest: attributedGuest(peer.Guest.Share, peer.Grantee(), "", peer.Key), Reason: truncate(reason, 128), Path: truncate(path, 2048)}
		if s, _, err := loadShare(tx, hexShare(peer.Guest.Share)); err == nil {
			event.Session = s.GetSession()
			event.Guest.Name = s.GetGranteeName()
		}
		return a.auditEvent(tx, event)
	})
}

// RefuseInvite records an invite keywire rejected on its signature or proof.
func (a *App) RefuseInvite(ctx context.Context, q keywire.AcceptRequest, reason string) error {
	return a.srv.Update(ctx, func(tx state.Tx) error {
		e := &apppb.AuditEvent{Kind: apppb.AuditKind_AUDIT_KIND_INVITE_REFUSED, Share: q.Share[:], Guest: attributedGuest(q.Share, q.Grantee, "", q.Device), Reason: truncate(reason, 128)}
		if s, _, err := loadShare(tx, hexShare(q.Share)); err == nil {
			e.Session = s.GetSession()
			e.Guest.Name = s.GetGranteeName()
		}
		return a.auditEvent(tx, e)
	})
}

// GuestSubscribed is a state.Options.OnSubscribed. It observes every role,
// records only guests, and must not block, so it records in the background.
func (a *App) GuestSubscribed(peer keywire.Peer, name string) {
	if peer.Guest == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), endTimeout)
		defer cancel()
		a.guestSubscribed(ctx, peer, name)
	}()
}

func (a *App) guestSubscribed(ctx context.Context, peer keywire.Peer, name string) {
	s, _, rest, err := a.guestName(ctx, peer, name)
	if err != nil || rest != "" && rest != "transcript" {
		return
	}
	_ = a.srv.Update(ctx, func(tx state.Tx) error {
		return a.auditEvent(tx, &apppb.AuditEvent{Kind: apppb.AuditKind_AUDIT_KIND_GUEST_VIEWED, Share: s.GetId(), Session: s.GetSession(), Guest: guestIdentity(s, peer)})
	})
}
