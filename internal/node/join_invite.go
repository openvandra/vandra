package node

import (
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/vandra/internal/app"
)

// joinInvite is where to join; with no secret, it knocks.
type joinInvite struct {
	url     string
	network keywire.NetworkID
	remote  keywire.Key
	secret  []byte
}

// knockLink is the link that knocks on the Node with key remote at base.
func knockLink(base string, network keywire.NetworkID, remote keywire.Key) string {
	return app.InviteLink{Network: network, ID: app.NewLinkID(), Key: remote, At: origin(base)}.String()
}

// parseJoinInvite reads an invite link, or its https twin, that says where
// its Node is: by at, or else the twin's page. A Node joins only directly.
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
		return joinInvite{}, errors.New("node: the invite reaches its Node only through a relay; use one from the Node's own address")
	case page != "":
		at = page
	default:
		return joinInvite{}, errors.New("node: the invite does not say where its Node is")
	}
	return joinInvite{strings.Replace(at, "http", "ws", 1) + "/ws", l.Network, l.Key, l.Secret}, nil
}
