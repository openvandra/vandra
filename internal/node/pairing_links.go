package node

import (
	"net/netip"
	"net/url"
	"strings"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/discovery"
	"github.com/Bowl42/vandra/internal/app"
)

// inviteLink is the invite id makes to its Network's Node; open, if not
// "", the session it opens.
func inviteLink(id identity, inv keywire.Invite, open string) app.InviteLink {
	return app.InviteLink{Network: id.Network, ID: inv.ID, Key: id.Keypair.Public, Secret: inv.Secret[:], Open: open}
}

// pairingLinks are an invite's https twins: on each of the Node's own
// pages, saying where it is, then on each Relay page, by its relay; with
// no Relay page, on the official web app if the Node has a non-loopback
// HTTPS address. Their links sit in the fragment,
// which never reaches a server log. A page no link can name is left out.
func pairingLinks(bases []string, id identity, inv keywire.Invite, open string, pages ...discovery.RelayPage) []string {
	var links []string
	add := func(page string, l app.InviteLink) {
		twin := l.Twin(page)
		if _, _, err := app.ParseInviteLink(twin); err == nil {
			links = append(links, twin)
		}
	}
	for _, base := range bases {
		page := origin(base)
		l := inviteLink(id, inv, open)
		l.At = page
		add(page, l)
	}
	relayed := len(links)
	if node, ok := id.Roster.NodeOf(id.Keypair.Public); ok {
		for _, p := range pages {
			l := inviteLink(id, inv, open)
			l.Via, l.Relay = p.Relay, [16]byte(node)
			add(origin(p.Page), l)
		}
	}
	if len(links) == relayed {
		l := inviteLink(id, inv, open)
		for _, base := range bases {
			u, err := url.Parse(base)
			if err != nil || u.Scheme != "https" || u.Hostname() == "" {
				continue
			}
			host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
			ip, _ := netip.ParseAddr(host)
			if host == "localhost" || strings.HasSuffix(host, ".localhost") ||
				ip.Unmap().IsLoopback() || ip.Unmap().IsUnspecified() {
				continue
			}
			l.At = origin(base)
			add(app.WebApp, l)
			break
		}
	}
	return links
}

// origin is base's scheme and host, in lower case as links write them.
func origin(base string) string {
	u, err := url.Parse(base)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Scheme + "://" + u.Host)
}
