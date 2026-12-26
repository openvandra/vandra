package app

import (
	"bytes"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
)

func guestIdentity(s *apppb.Share, peer keywire.Peer) *apppb.Guest {
	return attributedGuest(peer.Guest.Share, peer.Grantee(), s.GetGranteeName(), peer.Key)
}
func ownsGuest(g *apppb.Guest, peer keywire.Peer) bool {
	if peer.Guest == nil || g == nil || !bytes.Equal(g.GetShare(), peer.Guest.Share[:]) || g.GetAnonymous() != peer.Guest.Anonymous || !bytes.Equal(g.GetDevice(), peer.Key[:]) {
		return false
	}
	if peer.Guest.Anonymous {
		return len(g.GetNetwork()) == 0
	}
	return bytes.Equal(g.GetNetwork(), peer.Guest.Network[:])
}

func shareGrantee(s *apppb.Share, g keywire.Grantee) bool {
	return s.GetAnonymous() == g.Anonymous && bytes.Equal(s.GetGrantee(), g.ID[:])
}

func attributedGuest(share [16]byte, grantee keywire.Grantee, name string, device keywire.Key) *apppb.Guest {
	g := &apppb.Guest{Share: share[:], Anonymous: grantee.Anonymous, Name: name}
	if grantee.Anonymous {
		g.Device = grantee.ID[:]
	} else {
		g.Network = grantee.ID[:]
		if device != (keywire.Key{}) {
			g.Device = device[:]
		}
	}
	return g
}
