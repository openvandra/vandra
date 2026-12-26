package app

import (
	keywire "github.com/openvandra/keywire/go"
)

// Origin is who a request comes from, as this Node established it: from
// the key a connection proved and the role the roster gives it, or from
// the Node's own code path. It is never taken from what a request says.
type Origin struct {
	Kind OriginKind
	// Device is the member device's key, for OriginDevice.
	Device keywire.Key
	// Session is the URI of the session whose agent asked, for
	// OriginAgent.
	Session string
}

// OriginKind is what a request comes from.
type OriginKind uint8

const (
	// OriginUnknown is a request the Node cannot place, refused anything
	// that needs an origin.
	OriginUnknown OriginKind = iota
	// OriginDevice is one of the Network's member devices.
	OriginDevice
	// OriginGuest is a guest of a share.
	OriginGuest
	// OriginNode is another Node of the Network, as for a request it
	// forwards for one of its sessions.
	OriginNode
	// OriginAgent is a session's agent, through one of its tools.
	OriginAgent
	// OriginSelf is this Node, on its own, as for a scheduled check.
	OriginSelf
)

// originOf is the origin of a request a peer submitted.
func originOf(peer keywire.Peer) Origin {
	switch peer.Role {
	case keywire.RoleMember:
		return Origin{Kind: OriginDevice, Device: peer.Key}
	case keywire.RoleGuest:
		return Origin{Kind: OriginGuest}
	case keywire.RoleOwner:
		return Origin{Kind: OriginNode}
	}
	return Origin{}
}
