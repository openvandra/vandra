package node

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/openvandra/keywire/go/discovery"
	"github.com/openvandra/vandra/internal/app"
)

// Any page learns that a Node serves an address; only a page that may
// knock learns which Node it is: the Node's own, and at its LAN listener
// the official web app's, at an address that is the Node's own.
func TestNodeProbeTellsOnlyItsOwnPageWhichNode(t *testing.T) {
	dir := t.TempDir()
	id, err := loadIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	password, err := loadEntry(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(password.plugin.Close)
	ask := func(lan bool, remote, host, origin string) (probeAnswer, *httptest.ResponseRecorder) {
		r := httptest.NewRequest(http.MethodGet, "/vandra", nil)
		r.RemoteAddr, r.Host = remote, host
		r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, lanAddr))
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		var knocking func(*http.Request) bool
		if lan {
			knocking = func(r *http.Request) bool { return lanMayKnock(r, noPages, lanNamesOf) }
		}
		nodeProbe(id, password, knocking, trustedPairingHosts{}, nil).ServeHTTP(w, r)
		var answer probeAnswer
		if err := json.NewDecoder(w.Body).Decode(&answer); err != nil || answer.Vandra != "node" {
			t.Fatalf("answer %+v: %v", answer, err)
		}
		return answer, w
	}
	key := hex.EncodeToString(id.Keypair.Public[:])
	for _, c := range []struct {
		name                 string
		lan                  bool
		remote, host, origin string
		told                 bool
	}{
		{"its page on the local network", true, "192.168.1.20:5000", "192.168.1.10:7878", "", true},
		{"its page on the local network, by origin", true, "192.168.1.20:5000", "192.168.1.10:7878", "http://192.168.1.10:7878", true},
		{"its page at a loopback address", false, "127.0.0.1:5000", "127.0.0.1:7878", "", true},
		{"another page on the local network", true, "192.168.1.20:5000", "192.168.1.10:7878", "https://app.example.test", false},
		{"a site whose name is rebound to the Node, as its page", true, "192.168.1.20:5000", "rebound.example.test:7878", "http://rebound.example.test:7878", false},
		{"its page by its .local name", true, "192.168.1.20:5000", "studio.local:7878", "http://studio.local:7878", true},
		{"the web app on the local network", true, "192.168.1.20:5000", "192.168.1.10:7878", app.WebApp, true},
		{"the web app by the Node's .local name", true, "192.168.1.20:5000", "studio.local:7878", app.WebApp, true},
		{"the web app by a name rebound to the Node", true, "192.168.1.20:5000", "rebound.example.test:7878", app.WebApp, false},
		{"the web app by another address", true, "192.168.1.20:5000", "192.168.1.99:7878", app.WebApp, false},
		{"the web app at a loopback address", false, "127.0.0.1:5000", "127.0.0.1:7878", app.WebApp, false},
		{"another page at a loopback address", false, "127.0.0.1:5000", "127.0.0.1:7878", "http://127.0.0.1:9999", false},
		{"its page beyond, as through a tunnel", false, "127.0.0.1:5000", "node.example.test", "", false},
		{"a page beyond", false, "203.0.113.5:5000", "node.example.test", "https://app.example.test", false},
	} {
		answer, w := ask(c.lan, c.remote, c.host, c.origin)
		if told := answer.Node != nil; told != c.told || (told && answer.Node.Key != key) {
			t.Errorf("%s: told %v (%+v)", c.name, told, answer.Node)
		}
		want := ""
		switch {
		case c.origin == app.WebApp && c.told:
			want = app.WebApp
		case c.origin != "" && !c.told:
			want = "*"
		}
		if cors := w.Header().Get("Access-Control-Allow-Origin"); c.origin != "http://"+c.host && cors != want {
			t.Errorf("%s: CORS %q", c.name, cors)
		}
	}
}

// lanAddr is the address the Node's LAN listener is at in these tests, and
// lanNamesOf its .local names.
var (
	lanAddr    net.Addr = &net.TCPAddr{IP: net.ParseIP("192.168.1.10"), Port: 7878}
	lanNamesOf          = func() []string { return []string{"studio.local"} }
	noPages             = func() []discovery.RelayPage { return nil }
)
