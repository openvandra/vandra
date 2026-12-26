package node

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/openvandra/keywire/go/discovery"
	"github.com/openvandra/vandra/internal/app"
)

// At its LAN listener a Node takes knocks from devices' apps, and from its
// own page and the pages elsewhere that may knock, at an address that is
// its own; not from another page, nor by a name rebound to it, even one
// whose Origin is that name, as its own page's would be.
func TestOnlyPagesThatMayKnockDoAtTheLANListener(t *testing.T) {
	pages := func() []discovery.RelayPage {
		return []discovery.RelayPage{{Relay: "wss://relay.example.test", Page: "https://Pair.example.test/"}}
	}
	knocks := func(host, from string) bool {
		r := httptest.NewRequest(http.MethodGet, "/ws", nil)
		r.RemoteAddr, r.Host = "192.168.1.20:50000", host
		r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, lanAddr))
		if from != "" {
			r.Header.Set("Origin", from)
		}
		return lanMayKnock(r, pages, lanNamesOf)
	}
	for _, c := range [][2]string{
		{"192.168.1.10:7878", ""},
		{"192.168.1.10:7878", "http://192.168.1.10:7878"},
		{"192.168.1.10:7878", app.WebApp},
		{"192.168.1.10:7878", "http://127.0.0.1:47878"},
		{"192.168.1.10:7878", "https://pair.example.test"},
		{"Studio.local:7878", app.WebApp},
		{"studio.local:7878", "http://studio.local:7878"},
	} {
		if !knocks(c[0], c[1]) {
			t.Errorf("may not knock: %v", c)
		}
	}
	for _, c := range [][2]string{
		{"192.168.1.10:7878", "https://elsewhere.example"},
		{"192.168.1.10:7878", "http://127.0.0.1:47879"},
		{"192.168.1.10:7878", "http://localhost:47878"},
		{"rebound.example.test:7878", "http://127.0.0.1:47878"},
		{"rebound.example.test:7878", app.WebApp},
		{"rebound.example.test:7878", "http://rebound.example.test:7878"},
		{"other.local:7878", app.WebApp},
		{"192.168.1.99:7878", app.WebApp},
		{"localhost:7878", app.WebApp},
	} {
		if knocks(c[0], c[1]) {
			t.Errorf("knocked: %v", c)
		}
	}
}
