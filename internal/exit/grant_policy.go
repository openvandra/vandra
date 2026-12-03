package exit

import (
	"bytes"
	"encoding/base32"
	"strings"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/vandra/internal/apppb"
)

const GrantMarker = "vandra.exit.v1"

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
