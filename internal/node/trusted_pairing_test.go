package node

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"testing"

	"github.com/openvandra/keywire/go"
)

func TestTrustedPairingHostAndOrigin(t *testing.T) {
	trusted, err := parseTrustedPairingHosts(" node.example.test, *.nodes.example.test, 192.0.2.4, 198.51.100.0/24, fd00:1234::/48 ")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, host, origin string
		probe, want        bool
	}{
		{"domain", "node.example.test", "https://node.example.test", false, true},
		{"default port", "node.example.test:443", "https://node.example.test", false, true},
		{"distinct port", "node.example.test:7443", "https://node.example.test", false, false},
		{"invalid port", "node.example.test:65536", "https://node.example.test:65536", false, false},
		{"subdomains", "deep.studio.nodes.example.test", "https://deep.studio.nodes.example.test", false, true},
		{"apex", "nodes.example.test", "https://nodes.example.test", false, false},
		{"similar suffix", "othernodes.example.test", "https://othernodes.example.test", false, false},
		{"other trusted site", "node.example.test", "https://studio.nodes.example.test", false, false},
		{"individual IP", "192.0.2.4:7878", "http://192.0.2.4:7878", false, true},
		{"IPv4 range", "198.51.100.30:7878", "http://198.51.100.30:7878", false, true},
		{"outside range", "198.51.101.30:7878", "http://198.51.101.30:7878", false, false},
		{"IPv6 range", "[fd00:1234::1]:7878", "http://[fd00:1234::1]:7878", false, true},
		{"same-origin GET", "node.example.test", "", true, true},
		{"missing WebSocket origin", "node.example.test", "", false, false},
		{"opaque origin", "node.example.test", "null", false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/vandra", nil)
			r.Host = c.host
			r.Header.Set("Origin", c.origin)
			if strings.HasPrefix(c.origin, "https://") {
				r.Header.Set("X-Forwarded-Proto", "https")
			}
			if got := trusted.allows(r, c.probe); got != c.want {
				t.Fatalf("trusted %t, want %t", got, c.want)
			}
		})
	}
	for _, invalid := range []string{"*", "192.0.2.*", "203.0.113.0/33", "https://node.example.test", "node.example.test:443"} {
		if _, err := parseTrustedPairingHosts(invalid); err == nil {
			t.Fatalf("accepted malformed pairing host %q", invalid)
		}
	}
}

func TestTrustedPairingThroughHTTPSProxy(t *testing.T) {
	published := &publications{}
	n := startWith(t, shortDir(t), Config{
		PairingTrustedHosts: "*.nodes.example.test",
		hooks:               published.hooks(),
	})
	upstream, err := url.Parse("http" + strings.TrimPrefix(n.url, "ws"))
	if err != nil {
		t.Fatal(err)
	}
	upstream.Path = ""
	host := "desk.nodes.example.test"
	proxy := func(requestHost, origin, scheme string) *httptest.Server {
		rc := httptest.NewServer(&httputil.ReverseProxy{
			Rewrite: func(r *httputil.ProxyRequest) {
				r.SetURL(upstream)
				r.Out.Header.Set("X-Forwarded-Proto", scheme)
				r.Out.Host = requestHost
				r.Out.Header.Set("Origin", origin)
			},
		})
		t.Cleanup(rc.Close)
		return rc
	}
	allowed := proxy(host, "https://"+host, "https")
	unmarked := proxy(host, "https://"+host, "")
	blocked := proxy(host, "https://elsewhere.nodes.example.test", "https")
	downgraded := proxy(host, "http://"+host, "https")
	rewritten := proxy("localhost", "", "https")

	probe := func(server *httptest.Server) probeAnswer {
		t.Helper()
		res, err := server.Client().Get(server.URL + "/vandra")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		var answer probeAnswer
		if err := json.NewDecoder(res.Body).Decode(&answer); err != nil || answer.Vandra != "node" {
			t.Fatalf("probe from %s: node=%s decode=%v", server.URL, answer.Vandra, err)
		}
		return answer
	}
	if probe(allowed).Node == nil || probe(unmarked).Node == nil {
		t.Fatal("probe did not advertise a trusted site")
	}
	if probe(blocked).Node != nil || probe(downgraded).Node != nil || probe(rewritten).Node != nil {
		t.Fatal("probe advertised pairing to a different site")
	}

	pair := func(server *httptest.Server, code func(string)) error {
		t.Helper()
		kp, err := keywire.GenerateKeypair()
		if err != nil {
			return err
		}
		_, err = client(t, n.network, kp).Pair(ctx(t), "ws"+strings.TrimPrefix(server.URL, "http")+"/ws", n.key,
			nil, keywire.PairRequest{Kind: keywire.PairDevice, Name: "Browser"}, code)
		return err
	}
	for _, server := range []*httptest.Server{blocked, downgraded} {
		if err := pair(server, nil); err == nil || len(published.pending()) != 0 {
			t.Fatal("cross-origin browser reached approvals")
		}
	}
	if err := Join(ctx(t), JoinConfig{Dir: shortDir(t), Name: "Another Node"}, knockLink(allowed.URL, n.network, n.key)); err == nil || len(published.pending()) != 0 {
		t.Fatal("a trusted browser address accepted a Node join")
	}
	result := make(chan error, 1)
	code := make(chan string, 1)
	go func() { result <- pair(unmarked, func(value string) { code <- value }) }()
	eventually(t, func() bool { return len(published.pending()) == 1 })
	pending := published.pending()[0]
	select {
	case value := <-code:
		if value != pending.Code {
			t.Fatal("browser and Node showed different codes")
		}
	case <-ctx(t).Done():
		t.Fatal("browser did not show a code")
	}
	if !published.manager.AnswerPairing(pending.ID, true) {
		t.Fatal("approval failed")
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
}
