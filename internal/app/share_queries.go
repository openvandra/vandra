package app

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"slices"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

type shareQuery struct {
	a    *App
	name string
}

func (h shareQuery) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if !device(peer) {
		return nil, forbidden()
	}
	switch h.name {
	case "share.invite":
		q := &apppb.CreateInvite{}
		if proto.Unmarshal(args, q) != nil {
			return nil, invalid("malformed invite")
		}
		token, err := h.a.createShareInvite(ctx, q)
		if err != nil {
			return nil, err
		}
		return proto.Marshal(&apppb.ShareInvitation{Token: token})
	case "share.revoke":
		q := &apppb.RevokeShare{}
		if proto.Unmarshal(args, q) != nil || len(q.GetId()) != 16 {
			return nil, invalid("invalid share id")
		}
		changed := false
		err := h.a.update(ctx, func(tx state.Tx) error {
			s, r, err := loadShare(tx, hex.EncodeToString(q.GetId()))
			if err != nil {
				if rejection, ok := err.(*state.Rejection); ok && rejection.Code == "forbidden" {
					return &state.Rejection{Code: "not_found", Message: "no such share"}
				}
				return err
			}
			if s.GetState() == apppb.ShareState_SHARE_STATE_REVOKED || s.GetState() == apppb.ShareState_SHARE_STATE_EXPIRED {
				return nil
			}
			changed = true
			s.State, s.EndedMs = apppb.ShareState_SHARE_STATE_REVOKED, time.Now().UnixMilli()
			if err := saveShare(tx, s, r); err != nil {
				return err
			}
			return h.a.auditEvent(tx, &apppb.AuditEvent{Kind: apppb.AuditKind_AUDIT_KIND_SHARE_REVOKED, Share: s.GetId(), Session: s.GetSession(), By: peer.Key[:]})
		})
		if err == nil && changed {
			h.a.closeGuests([16]byte(q.GetId()))
		}
		return nil, err
	case "share.join":
		return nil, h.a.addShared(ctx, args)
	case "share.leave":
		q := &apppb.RemoveShared{}
		if proto.Unmarshal(args, q) != nil || len(q.GetId()) != 16 {
			return nil, invalid("invalid share id")
		}
		return nil, h.a.update(ctx, func(tx state.Tx) error {
			list, err := ids(tx, shared)
			if err != nil {
				return err
			}
			id := hex.EncodeToString(q.GetId())
			if err := tx.Delete(shared, id); err != nil {
				return err
			}
			return saveIDs(tx, shared, slices.DeleteFunc(list, func(v string) bool { return v == id }))
		})
	}
	return nil, forbidden()
}

func (a *App) createShareInvite(ctx context.Context, q *apppb.CreateInvite) ([]byte, error) {
	now := time.Now()
	if q.GetLevel() < apppb.ShareLevel_SHARE_LEVEL_VIEW || q.GetLevel() > apppb.ShareLevel_SHARE_LEVEL_MANAGE || len(q.GetInviteKey()) != ed25519.PublicKeySize || len(q.GetTitle()) > maxTitle {
		return nil, invalid("invalid invite")
	}
	if q.GetExpiresMs() < 0 || q.GetExpiresMs() != 0 && q.GetExpiresMs() <= now.UnixMilli() {
		return nil, invalid("expiry must be in the future")
	}
	if q.GetLevel() >= apppb.ShareLevel_SHARE_LEVEL_APPROVE && (q.GetExpiresMs() == 0 || q.GetExpiresMs() > now.Add(7*24*time.Hour).UnixMilli()) {
		return nil, invalid("APPROVE and MANAGE expire within seven days")
	}
	if q.GetLevel() >= apppb.ShareLevel_SHARE_LEVEL_MESSAGE && q.GetWhole() == nil {
		return nil, invalid("MESSAGE and higher levels require whole scope")
	}
	var session *apppb.Session
	if err := a.update(ctx, func(tx state.Tx) error { var err error; session, err = loadSession(tx, q.GetSession()); return err }); err != nil {
		return nil, err
	}
	if a.ShareTokens == nil || a.ShareNetwork == nil {
		return nil, &state.Rejection{Code: "unavailable", Message: "sharing is unavailable"}
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, err
	}
	key := hex.EncodeToString(id[:])
	scope, blobs, err := a.inviteScope(ctx, q, key)
	if err != nil {
		return nil, err
	}
	title := q.GetTitle()
	if title == "" {
		title = session.GetTitle()
	}
	g := &apppb.Grant{Session: q.GetSession(), Level: q.GetLevel(), Scope: scope, ExpiresMs: q.GetExpiresMs(), Title: title, Sharer: a.ShareNetwork.NetworkName(), Review: q.GetReview()}
	grant, err := proto.Marshal(g)
	if err != nil {
		return nil, err
	}
	if len(grant) > 4096 {
		return nil, invalid("grant too large")
	}
	redeem := now.Add(24 * time.Hour)
	token, err := a.ShareTokens.SignInvite(id, ed25519.PublicKey(q.GetInviteKey()), grant, redeem)
	if err != nil {
		return nil, err
	}
	if len(token) > state.DefaultLimits().MaxQueryArgs {
		return nil, invalid("invite token too large")
	}
	err = a.update(ctx, func(tx state.Tx) error {
		if _, err := loadSession(tx, q.GetSession()); err != nil {
			return err
		}
		list, err := ids(tx, shares)
		if err != nil {
			return err
		}
		if len(list) >= maxShares {
			return busy()
		}
		pending := 0
		for _, id := range list {
			s, _, err := loadShare(tx, id)
			if err != nil {
				return err
			}
			if s.GetSession() == q.GetSession() && s.GetState() == apppb.ShareState_SHARE_STATE_PENDING && s.GetRedeemByMs() > now.UnixMilli() {
				pending++
			}
		}
		if pending >= maxPendingInvites {
			return busy()
		}
		for name, b := range blobs {
			if err := putShareBlob(tx, name, b); err != nil {
				return err
			}
		}
		s := &apppb.Share{Id: id[:], Session: q.GetSession(), Level: q.GetLevel(), Scope: scope, Title: title, State: apppb.ShareState_SHARE_STATE_PENDING, CreatedMs: now.UnixMilli(), RedeemByMs: redeem.UnixMilli(), ExpiresMs: q.GetExpiresMs(), Review: q.GetReview()}
		if err := saveShare(tx, s, &shareRecord{Grant: grant, InviteKey: q.GetInviteKey()}); err != nil {
			return err
		}
		if err := saveIDs(tx, shares, append(list, key)); err != nil {
			return err
		}
		return a.auditEvent(tx, &apppb.AuditEvent{Kind: apppb.AuditKind_AUDIT_KIND_INVITE_CREATED, Share: id[:], Session: q.GetSession()})
	})
	return token, err
}

func (a *App) addShared(ctx context.Context, args []byte) error {
	q := &apppb.AddShared{}
	if proto.Unmarshal(args, q) != nil || len(q.GetShare()) == 0 || len(q.GetShare()) > state.DefaultLimits().MaxQueryArgs || len(q.GetReach().GetNetwork()) != 32 || len(q.GetReach().GetNodeKey()) != 32 || a.ShareTokens == nil {
		return invalid("invalid shared token")
	}
	reach := q.GetReach()
	if len(reach.GetEndpoints()) > 32 || len(reach.GetRelays()) > 32 {
		return invalid("too many addresses")
	}
	token, err := a.VerifyShareToken(q.GetShare(), keywire.NetworkID(reach.GetNetwork()), time.Now())
	network, _ := a.self()
	if err != nil || token.Kind != keywire.TokenShare || token.Grantee.Anonymous || token.Grantee.ID != [32]byte(network) || token.NodeKey != keywire.Key(reach.GetNodeKey()) || !token.Expires.IsZero() && !time.Now().Before(token.Expires) {
		return invalid("invalid shared token")
	}
	grant := &apppb.Grant{}
	if proto.Unmarshal(token.Grant, grant) != nil || len(token.Grant) > 4096 || !validGrant(grant) {
		return invalid("invalid grant")
	}
	return a.update(ctx, func(tx state.Tx) error {
		list, err := ids(tx, shared)
		if err != nil {
			return err
		}
		id := hex.EncodeToString(token.Share[:])
		if !slices.Contains(list, id) {
			if len(list) >= maxShares {
				return busy()
			}
			list = append(list, id)
		}
		if err := putMessage(tx, shared, id, &apppb.Shared{Id: token.Share[:], Share: q.GetShare(), Reach: reach, Grant: grant, AddedMs: time.Now().UnixMilli()}); err != nil {
			return err
		}
		return saveIDs(tx, shared, list)
	})
}

func validGrant(g *apppb.Grant) bool {
	if !validID(g.GetSession()) || g.GetLevel() < apppb.ShareLevel_SHARE_LEVEL_VIEW || g.GetLevel() > apppb.ShareLevel_SHARE_LEVEL_MANAGE || g.GetScope().GetKind() == nil {
		return false
	}
	if g.GetLevel() >= apppb.ShareLevel_SHARE_LEVEL_MESSAGE && g.GetScope().GetWhole() == nil {
		return false
	}
	return g.GetLevel() < apppb.ShareLevel_SHARE_LEVEL_APPROVE || g.GetExpiresMs() > 0
}
