package node

import (
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/app"
)

// joinInvite is where to join; with no secret, it knocks. With a relay,
// url is that relay's, through which the Node of that id is reached.
type joinInvite struct {
	url     string
	network keywire.NetworkID
	remote  keywire.Key
	secret  []byte
	relay   keywire.NodeID
}

// knockLink is the link that knocks on the Node with key remote at base.
func knockLink(base string, network keywire.NetworkID, remote keywire.Key) string {
	return app.InviteLink{Network: network, ID: app.NewLinkID(), Key: remote, At: origin(base)}.String()
}

// parseJoinInvite reads an invite link, or its https twin, that says where
// its Node is: by at, through the relay it names, or else the twin's page.
func parseJoinInvite(link string) (joinInvite, error) {
	if !utf8.ValidString(link) {
		return joinInvite{}, errors.New("node: malformed invite link")
	}
	l, page, err := app.ParseInviteLink(link)
	if errors.Is(err, app.ErrUnsupportedLink) {
		return joinInvite{}, errors.New("node: this link needs a newer Vandra")
	}
	if err != nil {
		return joinInvite{}, errors.New("node: malformed invite link")
	}
	at := l.At
	switch {
	case at != "":
	case l.Via != "":
		via, err := ValidateRelays([]string{l.Via})
		if err != nil {
			return joinInvite{}, errors.New("node: malformed invite link")
		}
		return joinInvite{via[0], l.Network, l.Key, l.Secret, keywire.NodeID(l.Relay)}, nil
	case page != "":
		at = page
	default:
		return joinInvite{}, errors.New("node: the invite does not say where its Node is")
	}
	return joinInvite{strings.Replace(at, "http", "ws", 1) + "/ws", l.Network, l.Key, l.Secret, keywire.NodeID{}}, nil
}
