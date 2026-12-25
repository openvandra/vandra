package node

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/discovery"
	"github.com/openvandra/keywire/go/nodekit/lan"
	"github.com/openvandra/vandra/internal/app"
)

// A page on this computer finds its Node, if it is one that may knock.
func TestLocalDiscoveryAnswersOnlyPagesThatMayKnock(t *testing.T) {
	n := start(t, shortDir(t))
	base := strings.TrimSuffix(strings.Replace(n.url, "ws", "http", 1), "/ws")
	ask := func(origin, host string) *http.Response {
		req, _ := http.NewRequest(http.MethodGet, base+"/discovery", nil)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if host != "" {
			req.Host = host
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = resp.Body.Close() })
		return resp
	}
	resp := ask(app.WebApp, "")
	var answer localAnswer
	err := json.NewDecoder(resp.Body).Decode(&answer)
	got := answer.Node
	if err != nil || resp.StatusCode != http.StatusOK || answer.Nearby == nil ||
		resp.Header.Get("Access-Control-Allow-Origin") != app.WebApp ||
		got.Network != hex.EncodeToString(n.network[:]) || got.Key != hex.EncodeToString(n.key[:]) || got.Password {
		t.Fatalf("web app: %d %+v %v", resp.StatusCode, got, err)
	}
	if resp := ask("https://elsewhere.example", ""); resp.StatusCode != http.StatusForbidden || resp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("another page: %d", resp.StatusCode)
	}
	// Forwarded here for another host, as by a tunnel, it is not local.
	if resp := ask(app.WebApp, "node.example.test"); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("forwarded: %d", resp.StatusCode)
	}
}

func TestOnlyALocalPageThatMayKnocksDoes(t *testing.T) {
	pages := func() []discovery.RelayPage {
		return []discovery.RelayPage{{Relay: "wss://relay.example.test", Page: "https://Pair.example.test/"}}
	}
	knocks := func(remote, host, from string) bool {
		r := httptest.NewRequest(http.MethodGet, "/ws", nil)
		r.RemoteAddr, r.Host = remote, host
		if from != "" {
			r.Header.Set("Origin", from)
		}
		return knockingOrigin(r, pages)
	}
	for _, from := range []string{app.WebApp, "https://pair.example.test", "http://127.0.0.1:7878", "http://localhost:7878"} {
		if !knocks("127.0.0.1:50000", "127.0.0.1:7878", from) {
			t.Errorf("%s may not knock", from)
		}
	}
	for _, c := range [][3]string{
		{"127.0.0.1:50000", "127.0.0.1:7878", ""},
		{"127.0.0.1:50000", "127.0.0.1:7878", "https://elsewhere.example"},
		{"127.0.0.1:50000", "127.0.0.1:7878", "http://localhost:3000"},
		{"127.0.0.1:50000", "127.0.0.1:7878", "http://127.0.0.1:47878"},
		{"192.0.2.7:50000", "127.0.0.1:7878", app.WebApp},
		{"127.0.0.1:50000", "node.example.test", app.WebApp},
	} {
		if knocks(c[0], c[1], c[2]) {
			t.Errorf("knocked: %v", c)
		}
	}
}

// The Nodes heard on the local network are told of, bounded, without this
// one, each with the link that knocks on it from its own page.
func TestLANNodesAreListedWithTheirOwnPages(t *testing.T) {
	self := keywire.Key{1}
	found := []lan.Found{{Name: "Self", Key: self, URL: "ws://10.0.0.1:7878/ws"}}
	for i := range maxLANNodes + 4 {
		found = append(found, lan.Found{Name: "Studio", Network: keywire.NetworkID{9}, Key: keywire.Key{2, byte(i)}, URL: "ws://10.0.0.2:7878/ws"})
	}
	looked := make(chan struct{}, 4)
	s := &lanSeen{ctx: t.Context(), self: self, nodes: []lanNode{}, browse: func(context.Context) ([]lan.Found, error) {
		looked <- struct{}{}
		return found, nil
	}}
	if got := s.list(); len(got) != 0 {
		t.Fatalf("listed before looking: %v", got)
	}
	<-looked
	eventually(t, func() bool { return len(s.list()) > 0 })
	got := s.list()
	if len(got) != maxLANNodes || got[0].Key == self.String() {
		t.Fatalf("listed %d, first %s", len(got), got[0].Key)
	}
	inv := readInvite(t, got[0].Link)
	if inv.At != "http://10.0.0.2:7878" || !strings.HasPrefix(got[0].Link, inv.At+"/#/") || inv.Secret != nil {
		t.Fatalf("link %s", got[0].Link)
	}
	if len(looked) != 0 {
		t.Fatal("looked again while fresh")
	}
}
