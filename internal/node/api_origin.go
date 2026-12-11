package node

import (
	"net"
	"net/http"
	"net/url"
	"strings"
)

// apiFromPages guards the API (/api and /mcp) from web pages. A request
// with no Origin, a native client's, passes. One with an Origin, a
// browser's, passes only from the Node's own page at a name the Node
// trusts: a page of a site whose name is rebound to the Node's address
// (DNS rebinding) has an Origin equal to its Host, so Origin==Host alone
// lets it in; the Host must also be the Node's own, as lanHost says.
func apiFromPages(next http.Handler, names func() []string, trusted trustedPairingHosts) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		from := r.Header.Get("Origin")
		if from != "" && (!sameOriginAsHost(from, r.Host) || !trustedHost(r, names, trusted)) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"code":"forbidden","message":"not from a page of another origin"}` + "\n"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// sameOriginAsHost says whether origin is a page at host, over http or
// https.
func sameOriginAsHost(origin, host string) bool {
	u, err := url.Parse(origin)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.User == nil &&
		u.Path == "" && u.RawQuery == "" && u.Fragment == "" && strings.EqualFold(u.Host, host)
}

// trustedHost says whether r's Host is a name of the Node's own: one a
// certificate proved over TLS, the address the request came to or the
// Node's .local name (lanHost), localhost from this computer, or one of
// the hosts the owner trusts behind a proxy.
func trustedHost(r *http.Request, names func() []string, trusted trustedPairingHosts) bool {
	if r.TLS != nil || lanHost(r, names) {
		return true
	}
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	if strings.EqualFold(host, "localhost") && loopbackRequest(r) {
		return true
	}
	return trusted.contains(host)
}
