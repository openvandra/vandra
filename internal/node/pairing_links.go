package node

import (
	"net/netip"
	"net/url"
	"strings"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/discovery"
	"github.com/openvandra/vandra/internal/app"
)

// inviteLink is the invite id makes to its Network's Node; open, if not
// "", the session it opens.
func inviteLink(id identity, inv keywire.Invite, open string) app.InviteLink {
	return app.InviteLink{Network: id.Network, ID: inv.ID, Key: id.Keypair.Public, Secret: inv.Secret[:], Open: open}
}

// pairingLinks puts each invite on a page that can dial its Node. Only
// the local command can offer a link to the Node's loopback listener.
func pairingLinks(bases []string, id identity, inv keywire.Invite, open string, local bool, relays []keywire.RelayState, pages ...discovery.RelayPage) []string {
	var links []string
	add := func(page string, l app.InviteLink) {
		twin := l.Twin(page)
		if _, _, err := app.ParseInviteLink(twin); err == nil {
			links = append(links, twin)
		}
	}
	https := ""
	for _, base := range bases {
		u, err := url.Parse(base)
		if err != nil || u.Hostname() == "" {
			continue
		}
		here := localPairingHost(u.Hostname())
		if here && !local {
			continue
		}
		page := origin(base)
		l := inviteLink(id, inv, open)
		l.At = page
		add(page, l)
		if !here && https == "" && u.Scheme == "https" {
			https = page
		}
	}
	direct := len(links)
	if node, ok := id.Roster.NodeOf(id.Keypair.Public); ok {
		l := inviteLink(id, inv, open)
		l.Relay = [16]byte(node)
		for _, p := range pages {
			page, pageErr := url.Parse(p.Page)
			relay, relayErr := url.Parse(p.Relay)
			if pageErr != nil || relayErr != nil || !local &&
				(localPairingHost(page.Hostname()) || localPairingHost(relay.Hostname())) {
				continue
			}
			l.Via = p.Relay
			add(origin(p.Page), l)
		}
		if len(links) == direct {
			for _, relay := range relays {
				u, err := url.Parse(relay.URL)
				if relay.Connected && err == nil && u.Scheme == "wss" && !localPairingHost(u.Hostname()) {
					l.Via = relay.URL
					add(app.WebApp, l)
					break
				}
			}
		}
	}
	if len(links) == direct && https != "" {
		l := inviteLink(id, inv, open)
		l.At = https
		add(app.WebApp, l)
	}
	return links
}

func localPairingHost(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	ip, _ := netip.ParseAddr(host)
	return host == "localhost" || strings.HasSuffix(host, ".localhost") ||
		ip.Unmap().IsLoopback() || ip.Unmap().IsUnspecified()
}

// origin is base's scheme and host, in lower case as links write them.
func origin(base string) string {
	u, err := url.Parse(base)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Scheme + "://" + u.Host)
}
