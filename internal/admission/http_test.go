package admission

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestHTTPBoundariesAndCancellation(t *testing.T) {
	q := HTTPRequest{Method: "POST", URI: "/auth/example/redeem", Host: "node.example.test", Secure: true, RemoteAddr: "192.0.2.1:1234", Body: []byte("synthetic")}
	p := testPlugin(t, "http-allow")
	if !p.SupportsHTTP() {
		t.Fatal("HTTP capability lost")
	}
	if res, err := p.HTTP(t.Context(), q); err != nil || string(res.Body) != "synthetic" {
		t.Fatalf("HTTP: %+v %v", res, err)
	}
	for _, bad := range []HTTPRequest{
		{Method: "DELETE", URI: q.URI}, {Method: "GET", URI: "https://other.example.test/"}, {Method: "GET", URI: q.URI, Body: make([]byte, MaxHTTPBody+1)}, {Method: "GET", URI: q.URI, Header: http.Header{"Authorization": {"synthetic"}}}, {Method: "GET", URI: q.URI, Header: http.Header{"Origin": {"bad\r\nheader"}}},
	} {
		if _, err := p.HTTP(t.Context(), bad); err == nil {
			t.Fatal("invalid HTTP request accepted")
		}
	}
	if _, err := testPlugin(t, "allow").HTTP(t.Context(), q); err == nil {
		t.Fatal("HTTP dispatched without capability")
	}
	for _, mode := range []string{"http-header", "http-body", "http-timeout"} {
		t.Run(mode, func(t *testing.T) {
			child := testPlugin(t, mode)
			ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
			defer cancel()
			if _, err := child.HTTP(ctx, q); err == nil {
				t.Fatal("bad response or timeout accepted")
			}
			if _, err := child.HTTP(t.Context(), q); !errors.Is(err, errBackoff) {
				t.Fatalf("failed process not stopped: %v", err)
			}
		})
	}
}

func TestBrowserHeadersAndSecretIsolation(t *testing.T) {
	h := BrowserHeaders(http.Header{"Origin": {"https://web.example.test"}, "Cookie": {"synthetic"}, "X-Forwarded-For": {"198.51.100.1"}, "Authorization": {"synthetic"}})
	if len(h) != 2 || h.Get("Origin") == "" || h.Get("Cookie") == "" {
		t.Fatal("browser header allowlist failed")
	}
	t.Setenv("VANDRA_OIDC_PROVIDERS_WORK_CLIENT_SECRET", "synthetic")
	contains := func(env []string) bool {
		for _, entry := range env {
			if strings.HasPrefix(entry, "VANDRA_OIDC_PROVIDERS_WORK_CLIENT_SECRET=") {
				return true
			}
		}
		return false
	}
	if contains(pluginEnvironment("example")) || !contains(pluginEnvironment("oidc")) {
		t.Fatal("OIDC secret environment isolation failed")
	}
	ClearOIDCSecrets()
	if contains(pluginEnvironment("oidc")) {
		t.Fatal("OIDC secret retained in parent environment")
	}
}
