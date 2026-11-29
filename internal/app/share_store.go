package app

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	shares            = "shares"
	sharePrivate      = "share-state"
	audit             = "audit"
	reviews           = "reviews"
	shared            = "shared"
	maxShares         = 1000
	maxPendingInvites = 64
	maxAudit          = 10000
	maxReviews        = 256
	maxReviewBytes    = 128 << 10
	maxGuestUploads   = 128
)

type shareRecord struct {
	Grant     []byte
	InviteKey []byte
	Token     []byte
	// Spent is permanent, even when the share subsequently expires or is revoked.
	Spent bool
}

type shareIDs struct{ IDs []string }

func ids(tx state.Tx, collection string) ([]string, error) {
	b, _, err := tx.Get(sharePrivate, collection)
	if err != nil || len(b) == 0 {
		return nil, err
	}
	var v shareIDs
	err = json.Unmarshal(b, &v)
	return v.IDs, err
}

func saveIDs(tx state.Tx, collection string, v []string) error {
	b, err := json.Marshal(shareIDs{v})
	if err != nil {
		return err
	}
	return tx.Put(sharePrivate, collection, b)
}

func putMessage(tx state.Tx, collection, id string, m proto.Message) error {
	b, err := proto.Marshal(m)
	if err != nil {
		return err
	}
	return tx.Put(collection, id, b)
}

func loadShare(tx state.Tx, id string) (*apppb.Share, *shareRecord, error) {
	b, ok, err := tx.Get(shares, id)
	if err != nil {
		return nil, nil, err
	}
	if !ok {
		return nil, nil, forbidden()
	}
	s := &apppb.Share{}
	if err := proto.Unmarshal(b, s); err != nil {
		return nil, nil, err
	}
	b, _, err = tx.Get(sharePrivate, "record/"+id)
	if err != nil {
		return nil, nil, err
	}
	r := &shareRecord{}
	err = json.Unmarshal(b, r)
	return s, r, err
}

func saveShare(tx state.Tx, s *apppb.Share, r *shareRecord) error {
	id := hex.EncodeToString(s.GetId())
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if err := tx.Put(sharePrivate, "record/"+id, b); err != nil {
		return err
	}
	return putMessage(tx, shares, id, s)
}

func grantOf(r *shareRecord) (*apppb.Grant, error) {
	g := &apppb.Grant{}
	err := proto.Unmarshal(r.Grant, g)
	return g, err
}

func shareExpiry(s *apppb.Share) int64 {
	if s.GetState() == apppb.ShareState_SHARE_STATE_PENDING {
		if s.GetExpiresMs() != 0 && s.GetExpiresMs() < s.GetRedeemByMs() {
			return s.GetExpiresMs()
		}
		return s.GetRedeemByMs()
	}
	return s.GetExpiresMs()
}

func liveShare(s *apppb.Share, now time.Time) bool {
	return s.GetState() == apppb.ShareState_SHARE_STATE_ACTIVE && (s.GetExpiresMs() == 0 || now.UnixMilli() < s.GetExpiresMs())
}

func (a *App) auditEvent(tx state.Tx, e *apppb.AuditEvent) error {
	e.AtMs = time.Now().UnixMilli()
	// The time prefix trims retention without loading event bodies.
	e.Id = fmt.Sprintf("%012x", e.GetAtMs()) + newRequestID()[:16]
	keep, err := a.pruneAudit(tx, time.UnixMilli(e.GetAtMs()))
	if err != nil {
		return err
	}
	for len(keep) >= maxAudit {
		if err := tx.Delete(audit, keep[0]); err != nil {
			return err
		}
		keep = keep[1:]
	}
	if err := putMessage(tx, audit, e.GetId(), e); err != nil {
		return err
	}
	return saveIDs(tx, audit, append(keep, e.GetId()))
}

func (a *App) pruneAudit(tx state.Tx, now time.Time) ([]string, error) {
	list, err := ids(tx, audit)
	if err != nil {
		return nil, err
	}
	cutoff := now.Add(-90 * 24 * time.Hour).UnixMilli()
	for len(list) > 0 {
		at, err := strconv.ParseInt(list[0][:12], 16, 64)
		if err != nil {
			return nil, err
		}
		if at >= cutoff {
			break
		}
		if err := tx.Delete(audit, list[0]); err != nil {
			return nil, err
		}
		list = list[1:]
	}
	return list, nil
}
