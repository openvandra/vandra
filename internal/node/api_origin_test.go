package node

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A page of a site whose name is rebound to the Node's address sends an
// Origin equal to its Host: the API refuses it, at a Host the Node does
// not own, while the Node's own page and native clients, which send no
// Origin, pass.
func TestTheAPIRefusesAPageRebindingItsNameToTheNode(t *testing.T) {
	trusted, err := parseTrustedPairingHosts("vandra.example.com")
	if err != nil {
		t.Fatal(err)
	}
	guard := apiFromPages(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}),
		func() []string { return []string{"studio.local"} }, trusted)
	lanAddr := &net.TCPAddr{IP: net.ParseIP("192.168.1.2"), Port: 7878}
	loopAddr := &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 7878}
	for _, c := range []struct {
		label, from, host, origin string
		at                        net.Addr
		tls                       bool
		want                      int
	}{
		{"a rebound name on the local network", "192.168.1.9:5000", "evil.example:7878", "http://evil.example:7878", lanAddr, false, 403},
		{"a rebound .local name not the Node's", "192.168.1.9:5000", "other.local:7878", "http://other.local:7878", lanAddr, false, 403},
		{"a rebound name on this computer", "127.0.0.1:5000", "evil.example:7878", "http://evil.example:7878", loopAddr, false, 403},
		{"another site's page at the Node's address", "192.168.1.9:5000", "192.168.1.2:7878", "https://evil.example", lanAddr, false, 403},
		{"the Node's page at its LAN address", "192.168.1.9:5000", "192.168.1.2:7878", "http://192.168.1.2:7878", lanAddr, false, 200},
		{"the Node's page at its .local name", "192.168.1.9:5000", "studio.local:7878", "http://studio.local:7878", lanAddr, false, 200},
		{"the Node's page at localhost", "127.0.0.1:5000", "localhost:7878", "http://localhost:7878", loopAddr, false, 200},
		{"a host the owner trusts behind a proxy", "127.0.0.1:5000", "vandra.example.com", "https://vandra.example.com", loopAddr, false, 200},
		{"a name a certificate proved", "192.168.1.9:5000", "studio.example:7443", "https://studio.example:7443", lanAddr, true, 200},
		{"a native client, with no Origin", "192.168.1.9:5000", "evil.example:7878", "", lanAddr, false, 200},
	} {
		for _, path := range []string{"/api/session.list", "/mcp"} {
			r := httptest.NewRequest(http.MethodPost, "http://"+c.host+path, nil)
			r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, c.at))
			r.RemoteAddr, r.Host = c.from, c.host
			if c.origin != "" {
				r.Header.Set("Origin", c.origin)
			}
			if c.tls {
				r.TLS = &tls.ConnectionState{}
			}
			w := httptest.NewRecorder()
			guard.ServeHTTP(w, r)
			if w.Code != c.want {
				t.Errorf("%s, %s: %d, want %d", c.label, path, w.Code, c.want)
			}
		}
	}
}
