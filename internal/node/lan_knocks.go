package node

import (
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"

	"github.com/openvandra/keywire/go/discovery"
	"github.com/openvandra/vandra/internal/app"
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

// Both phone apps serve their WebView from this fixed origin. It may
// knock on LAN listeners, with the usual pairing approval.
const phoneOrigin = "http://127.0.0.1:47878"

// lanMayKnock says whether r may knock at the Node's LAN listener: from a
// device's app, or from the Node's own page or one elsewhere that may, at
// a Host that is the Node's own. A site whose name is rebound to the Node
// is its own page by Origin alone.
func lanMayKnock(r *http.Request, pages func() []discovery.RelayPage, names func() []string) bool {
	from := r.Header.Get("Origin")
	if from == "" {
		return true
	}
	return (from == "http://"+r.Host || from == phoneOrigin || mayKnockFrom(from, pages)) && lanHost(r, names)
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
