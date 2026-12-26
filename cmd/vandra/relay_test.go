package main

import (
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/discovery"
	"github.com/openvandra/vandra/internal/app"
)

func TestRelayKeyPersisted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "relay-key.json")
	first, err := relayKey(path)
	if err != nil {
		t.Fatal(err)
	}
	second, err := relayKey(path)
	if err != nil || first != second {
		t.Fatal("key changed", err)
	}
	stat, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !privateMode(stat.Mode()) {
		t.Fatal("key permissions")
	}
	if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := relayKey(path); err == nil {
		t.Fatal("empty key accepted")
	}
}

func TestRelayFlagsPassedToService(t *testing.T) {
	fl := flag.NewFlagSet("test", flag.ContinueOnError)
	opts := nodeFlags(fl)
	if err := fl.Parse([]string{"--relay", "ws://first.example/", "--relay", "wss://second.example/ws"}); err != nil {
		t.Fatal(err)
	}
	urls, err := opts.relayConfig()
	if err != nil {
		t.Fatal(err)
	}
	if urls == nil || !reflect.DeepEqual(*urls, []string{"ws://first.example/", "wss://second.example/ws"}) {
		t.Fatal("flags not fixed")
	}
	s := &service{logs: t.TempDir()}
	if err := s.configureNode(opts); err != nil {
		t.Fatal(err)
	}
	var passed []string
	for i, v := range s.args {
		if v == "--relay" {
			passed = append(passed, s.args[i+1])
		}
	}
	if !reflect.DeepEqual(passed, *urls) {
		t.Fatal("service lost relay flags")
	}
}

func TestRelayRejectsInvalidFlags(t *testing.T) {
	for _, args := range [][]string{{"--network", "ab"}, {"--tls-cert", "cert.pem"}, {"--tls-key", "key.pem"}, {"extra"}, {"--page", "ftp://page.example/"}, {"--page", "https://page.example/?q"}, {"--page", "https://user@page.example/"}} {
		if err := runRelay(args); err == nil {
			t.Fatal("bad flags accepted")
		}
	}
}

// Only a relay naming a page answers lookups, and only that page's origin
// may read them from another origin.
func TestRelayAnswersLookupsForItsPage(t *testing.T) {
	relay, err := keywire.NewRelay(keywire.RelayConfig{Domain: app.Domain})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = relay.Close() })
	get := func(h http.Handler, method, path string, header ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		for i := 0; i+1 < len(header); i += 2 {
			r.Header.Set(header[i], header[i+1])
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	allowed := func(w *httptest.ResponseRecorder) string { return w.Header().Get("Access-Control-Allow-Origin") }
	origins, err := discoveryOrigins("https://page.example/")
	if err != nil {
		t.Fatal(err)
	}
	disc, err := discovery.New(discovery.Options{Domain: app.Domain, Origins: origins})
	if err != nil {
		t.Fatal(err)
	}
	on := relayHandler(relay, disc)
	for _, path := range []string{"/", "/index.html"} {
		if w := get(on, http.MethodGet, path); w.Code == http.StatusOK || strings.Contains(w.Body.String(), "<") {
			t.Fatalf("relay served a page at %s: %d", path, w.Code)
		}
	}
	// The official web app may look up Nodes at any relay.
	if w := get(on, http.MethodGet, "/nearby", "Origin", app.WebApp); allowed(w) != app.WebApp {
		t.Fatalf("nearby did not allow the web app: %q", allowed(w))
	}
	if got, _ := discoveryOrigins(app.WebApp + "/"); len(got) != 1 {
		t.Fatalf("the web app's origin twice: %v", got)
	}
	w := get(on, http.MethodGet, "/nearby", "Origin", "https://page.example")
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != "[]" || allowed(w) != "https://page.example" {
		t.Fatalf("nearby answered %d %q, allowing %q", w.Code, w.Body.String(), allowed(w))
	}
	for _, origin := range []string{"https://other.example", "http://page.example", "https://page.example.evil"} {
		if w := get(on, http.MethodGet, "/nearby", "Origin", origin); allowed(w) != "" {
			t.Fatalf("nearby allowed %s", origin)
		}
		if w := get(on, http.MethodOptions, "/reach", "Origin", origin, "Access-Control-Request-Method", "POST"); allowed(w) != "" {
			t.Fatalf("reach preflight allowed %s", origin)
		}
	}
	if w := get(on, http.MethodOptions, "/reach", "Origin", "https://page.example", "Access-Control-Request-Method", "POST"); allowed(w) != "https://page.example" || !strings.Contains(w.Header().Get("Access-Control-Allow-Headers"), "Content-Type") {
		t.Fatalf("reach preflight answered %d, allowing %q", w.Code, allowed(w))
	}
	post := func(h http.Handler, body string) int {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/reach", strings.NewReader(body)))
		return w.Code
	}
	if code := post(on, `{"code":"AB2C3D4E"}`); code != http.StatusNotFound {
		t.Fatalf("unknown code answered %d", code)
	}
	if code := post(on, `{"code":`); code != http.StatusBadRequest {
		t.Fatalf("malformed body answered %d", code)
	}
	if w := get(on, http.MethodGet, "/healthz"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"ok":true`) {
		t.Fatalf("health check answered %d", w.Code)
	}
}
