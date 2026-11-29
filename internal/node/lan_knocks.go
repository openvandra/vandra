package node

import (
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/discovery"
	"github.com/Bowl42/vandra/internal/app"
)

// A page served elsewhere, the official web app's or a Relay page's, may
// also find and knock on a Node on its local network, at the Node's LAN
// listener, where the browser lets it dial there. A page of another site
// whose name it points at the Node, as DNS rebinding does, may not: the
// Host must be the address the request came to or the Node's own .local
// name.

// mayKnockFrom says whether from is a page that may knock on this Node
// from elsewhere: the official web app's or one of its Relay pages'.
func mayKnockFrom(from string, pages func() []discovery.RelayPage) bool {
	if from == app.WebApp {
		return true
	}
	for _, p := range pages() {
		if origin(p.Page) == from {
			return true
		}
	}
	return false
}

// lanHost says whether r names the Node itself: the IP address it came to,
// or one of names, the Node's own .local names.
func lanHost(r *http.Request, names func() []string) bool {
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	host = strings.ToLower(strings.Trim(host, "[]"))
	if ip, err := netip.ParseAddr(host); err == nil {
		local, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
		if !ok {
			return false
		}
		at, err := netip.ParseAddrPort(local.String())
		return err == nil && at.Addr().Unmap() == ip.Unmap()
	}
	if !strings.HasSuffix(host, ".local") {
		return false
	}
	for _, name := range names() {
		if strings.EqualFold(name, host) {
			return true
		}
	}
	return false
}

// lanKnocks is the Node's WebSocket on the local network: it takes knocks
// where lanMayKnock says; from any other page, only paths of devices
// already paired.
func lanKnocks(network *keywire.Network, pages func() []discovery.RelayPage, names func() []string) http.Handler {
	knocks := network.Knocks()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if lanMayKnock(r, pages, names) {
			knocks.ServeHTTP(w, r)
			return
		}
		network.ServeHTTP(w, r)
	})
}

// lanMayKnock says whether r may knock at the Node's LAN listener: from a
// device's app, or from the Node's own page or one elsewhere that may, at
// a Host that is the Node's own. A site whose name is rebound to the Node
// is its own page by Origin alone.
func lanMayKnock(r *http.Request, pages func() []discovery.RelayPage, names func() []string) bool {
	from := r.Header.Get("Origin")
	if from == "" {
		return true
	}
	return (from == "http://"+r.Host || mayKnockFrom(from, pages)) && lanHost(r, names)
}

// lanNames are the .local names among a LAN listener's URLs.
func lanNames(urls []string) []string {
	var names []string
	for _, u := range urls {
		parsed, err := url.Parse(u)
		if err == nil && strings.HasSuffix(strings.ToLower(parsed.Hostname()), ".local") {
			names = append(names, strings.ToLower(parsed.Hostname()))
		}
	}
	return names
}
