package app

import (
	"errors"

	"github.com/openvandra/vandra/internal/app/internal/uri"
)

// ErrUnsupportedLink is a well-formed vandra:// link of a kind a newer
// Vandra may know.
var ErrUnsupportedLink = uri.ErrUnsupported

// InviteLink is an invite to a Network's Node: to pair a device or have a
// Node join. With no Secret it knocks.
type InviteLink struct {
	Network [32]byte
	// ID names the invite; a knock's names nothing kept.
	ID     [16]byte
	Key    [32]byte
	Secret []byte
	// At is where the Node's page is, as http(s)://host[:port].
	At string
	// Via is a relay that reaches the Node, whose id there is Relay.
	Via   string
	Relay [16]byte
	// Open is a session, by its id, to open once let in.
	Open string
}

// String is the invite's vandra:// link.
func (l InviteLink) String() string {
	inv := uri.Invite{Network: l.Network, ID: l.ID, Key: l.Key, At: l.At, Via: l.Via, Relay: l.Relay}
	if len(l.Secret) == len(inv.Secret) {
		inv.Secret, inv.HasSecret = [32]byte(l.Secret), true
	}
	if open, err := uri.ParseID(l.Open); err == nil {
		inv.Open, inv.HasOpen = open, true
	}
	return inv.String()
}

// Twin is the invite's https twin on page, an origin serving the web app.
func (l InviteLink) Twin(page string) string { return uri.Twin(page, l.String()) }

// ParseInviteLink reads an invite's vandra:// link or its https twin;
// page is the twin's origin, "" for a vandra:// link.
func ParseInviteLink(s string) (l InviteLink, page string, err error) {
	link, err := uri.ParseLink(s)
	if errors.Is(err, uri.ErrInvalid) {
		link, page, err = uri.ParseTwin(s)
	}
	if err != nil {
		return InviteLink{}, "", err
	}
	if link.Kind != uri.KindInvite {
		return InviteLink{}, "", errors.New("app: not an invite link")
	}
	inv := link.Invite
	l = InviteLink{Network: inv.Network, ID: inv.ID, Key: inv.Key, At: inv.At, Via: inv.Via, Relay: inv.Relay}
	if inv.HasSecret {
		l.Secret = inv.Secret[:]
	}
	if inv.HasOpen {
		l.Open = inv.Open.String()
	}
	return l, page, nil
}

// NewLinkID draws an id for a link.
func NewLinkID() [16]byte { return uri.NewID() }
