package app

import (
	"bytes"
	"context"
	"encoding/hex"
	"strings"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
)

func hexShare(id [16]byte) string { return hex.EncodeToString(id[:]) }

func (a *App) guestGrant(tx state.Tx, peer keywire.Peer, id []byte) (*apppb.Share, *apppb.Grant, error) {
	if peer.Role != keywire.RoleGuest || peer.Guest == nil || peer.Guest.Share == ([16]byte{}) || len(id) != 16 || !bytes.Equal(id, peer.Guest.Share[:]) {
		return nil, nil, forbidden()
	}
	s, r, err := loadShare(tx, hex.EncodeToString(id))
	if err != nil {
		return nil, nil, err
	}
	if !liveShare(s, time.Now()) || !shareGrantee(s, peer.Grantee()) {
		return nil, nil, forbidden()
	}
	g, err := grantOf(r)
	return s, g, err
}
func (a *App) guestName(ctx context.Context, peer keywire.Peer, name string) (*apppb.Share, *apppb.Grant, string, error) {
	id, rest, _ := strings.Cut(strings.TrimPrefix(name, "share/"), "/")
	if !strings.HasPrefix(name, "share/") || peer.Guest == nil || id != hex.EncodeToString(peer.Guest.Share[:]) {
		return nil, nil, "", forbidden()
	}
	var s *apppb.Share
	var g *apppb.Grant
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		var err error
		s, g, err = a.guestGrant(tx, peer, peer.Guest.Share[:])
		return err
	})
	return s, g, rest, err
}

// GuestConnected and GuestDisconnected are called by the Node for admitted connections.
func (a *App) GuestConnected(ctx context.Context, peer keywire.Peer, path string) error {
	return a.guestConnection(ctx, peer, path, true)
}
func (a *App) GuestDisconnected(ctx context.Context, peer keywire.Peer, path string) error {
	return a.guestConnection(ctx, peer, path, false)
}
func (a *App) guestConnection(ctx context.Context, peer keywire.Peer, path string, connected bool) error {
	if peer.Guest == nil || peer.Role != keywire.RoleGuest {
		return forbidden()
	}
	if a.isExitGrant(ctx, peer.Guest.Share) {
		if !connected {
			return nil
		}
		return a.checkExitPeer(ctx, peer, nil)
	}
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		s, r, err := loadShare(tx, hex.EncodeToString(peer.Guest.Share[:]))
		if err != nil {
			return err
		}
		if !shareGrantee(s, peer.Grantee()) {
			return forbidden()
		}
		kind := apppb.AuditKind_AUDIT_KIND_GUEST_DISCONNECTED
		if connected {
			if !liveShare(s, time.Now()) {
				return forbidden()
			}
			if s.GetGuests() >= 256 {
				return busy()
			}
			s.Guests++
			s.LastSeenMs = time.Now().UnixMilli()
			kind = apppb.AuditKind_AUDIT_KIND_GUEST_CONNECTED
		} else if s.GetGuests() > 0 {
			s.Guests--
			s.LastSeenMs = time.Now().UnixMilli()
		}
		if err := saveShare(tx, s, r); err != nil {
			return err
		}
		return a.auditEvent(tx, &apppb.AuditEvent{Kind: kind, Share: s.GetId(), Session: s.GetSession(), Guest: guestIdentity(s, peer), Path: truncate(path, 2048)})
	})
	if err != nil {
		_ = a.srv.Update(ctx, func(tx state.Tx) error {
			return a.auditEvent(tx, &apppb.AuditEvent{Kind: apppb.AuditKind_AUDIT_KIND_GUEST_REFUSED, Share: peer.Guest.Share[:], Guest: attributedGuest(peer.Guest.Share, peer.Grantee(), "", peer.Key), Path: truncate(path, 2048), Reason: "connection"})
		})
	}
	return err
}

func canAnswer(g *apppb.Grant, r *apppb.Request, peer keywire.Peer) bool {
	// The Node's own requests reach the owner's other sessions: theirs to
	// answer alone.
	if r.GetSessionId() != g.GetSession() || r.GetAnswer() != nil || r.GetPermission().GetNode() || r.GetStart() != nil {
		return false
	}
	if g.GetLevel() >= apppb.ShareLevel_SHARE_LEVEL_APPROVE {
		return true
	}
	return g.GetLevel() == apppb.ShareLevel_SHARE_LEVEL_MESSAGE && r.GetQuestions() != nil && ownsGuest(r.GetGuest(), peer)
}

func (a *App) resetShareGuests(ctx context.Context) error {
	return a.srv.Update(ctx, func(tx state.Tx) error {
		list, err := ids(tx, shares)
		if err != nil {
			return err
		}
		for _, id := range list {
			s, r, err := loadShare(tx, id)
			if err != nil {
				return err
			}
			if s.GetGuests() != 0 {
				s.Guests = 0
				if err := saveShare(tx, s, r); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
