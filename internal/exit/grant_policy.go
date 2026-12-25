package exit

import (
	"bytes"
	"encoding/base32"
	"math"
	"strings"
	"time"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
)

const GrantMarker = "vandra.exit.v1"

// NoExpiry is ExpiresMs of a grant the lender chose to have no end: an
// older reader takes it as far off, never as past.
const NoExpiry = math.MaxInt64

// MaxGrantLifetime bounds a grant that has an end.
const MaxGrantLifetime = 366 * 24 * time.Hour

// GrantEnd is when g ends, as a share token says it: zero for none.
func GrantEnd(g *apppb.ExitGrant) time.Time {
	if g.ExpiresMs == NoExpiry {
		return time.Time{}
	}
	return time.UnixMilli(g.ExpiresMs)
}

// validEnd says whether a grant may be set to end at end, zero for none.
func validEnd(end, now time.Time) bool {
	return end.IsZero() || end.After(now) && !end.After(now.Add(MaxGrantLifetime))
}

func endMs(end time.Time) int64 {
	if end.IsZero() {
		return NoExpiry
	}
	return end.UnixMilli()
}

// ActiveGrant includes the caller binding: an unredeemed offer grants nothing.
func ActiveGrant(g *apppb.ExitGrant, now time.Time) bool {
	return !g.Revoked && len(g.Caller) == 32 && now.UnixMilli() < g.ExpiresMs
}

func GrantPeer(g *apppb.ExitGrant, spent bool, grant []byte, peer keywire.Peer, now time.Time) bool {
	return peer.Role == keywire.RoleGuest && peer.Guest != nil && peer.Guest.Anonymous && peer.Guest.Share != ([16]byte{}) && spent && ActiveGrant(g, now) && bytes.Equal(g.Caller, peer.Key[:]) && bytes.Equal(peer.Guest.Grant, grant)
}

func GrantAcceptance(g *apppb.ExitGrant, spent bool, inviteKey, grant []byte, q keywire.AcceptRequest, now time.Time) bool {
	return !spent && !g.Revoked && now.UnixMilli() < g.ExpiresMs && now.UnixMilli() < g.RedeemByMs && q.Grantee.Anonymous && q.Grantee.ID != ([32]byte{}) && q.Grantee.ID == [32]byte(q.Device) && bytes.Equal(q.InviteKey, inviteKey) && bytes.Equal(q.Grant, grant)
}

func ValidProviderID(id string) bool {
	if len(id) != 26 {
		return false
	}
	encoding := base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)
	b, err := encoding.DecodeString(id)
	return err == nil && len(b) == 16 && encoding.EncodeToString(b) == id
}
func validEntry(entry *apppb.ExitEntry) bool {
	return entry != nil && entry.Agent != "" && len(entry.Agent) <= 32 && !strings.ContainsFunc(entry.Agent, func(r rune) bool { return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' }) && (entry.Provider == "" || ValidProviderID(entry.Provider))
}
