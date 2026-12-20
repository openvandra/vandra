package cloudflare

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// A Worker's host that this machine cannot look up, as a new one or one a
// resolver misdirects, is still checked on Cloudflare's edge.
func TestHealthCheckReachesTheWorkerOnTheEdge(t *testing.T) {
	var host string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host = r.Host
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer srv.Close()
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	c := newClient(fakeToken)
	c.lookupEdge = func(_ context.Context, name string) ([]string, error) {
		if name != edgeName {
			t.Errorf("looked up %q", name)
		}
		return []string{"127.0.0.1"}, nil
	}
	c.health = c.healthClient()
	if _, err := c.healthy(context.Background(), "http://relay.example.invalid:"+port+"/healthz"); err != nil {
		t.Fatal(err)
	}
	if host != "relay.example.invalid:"+port {
		t.Fatalf("asked as %q", host)
	}
}

// A health check this machine sends through a proxy goes to the proxy, not
// to the proxy's port on Cloudflare's edge.
func TestHealthCheckGoesThroughTheProxy(t *testing.T) {
	var asked string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = r.URL.String()
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer proxy.Close()
	c := newClient(fakeToken)
	// An edge address where nothing listens on the proxy's port.
	c.lookupEdge = func(context.Context, string) ([]string, error) { return []string{"::1"}, nil }
	c.proxy = func(*http.Request) (*url.URL, error) { return url.Parse(proxy.URL) }
	c.health = c.healthClient()
	if _, err := c.healthy(context.Background(), "http://relay.example.invalid/healthz"); err != nil {
		t.Fatal(err)
	}
	if asked != "http://relay.example.invalid/healthz" {
		t.Fatalf("proxy asked for %q", asked)
	}
}

type failedProbes struct{}

func (failedProbes) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host == "relay.example.invalid" {
		return nil, &net.DNSError{Err: "private resolver detail", Name: r.URL.Host}
	}
	return &http.Response{StatusCode: 503, Body: http.NoBody}, nil
}

func TestHealthFailureReportsOnlyEndpointsAndReasons(t *testing.T) {
	c := newClient(fakeToken)
	c.health.Transport = failedProbes{}
	_, err := c.awaitHealthy(t.Context(), 50*time.Millisecond, "deployment",
		"https://relay.example.invalid/healthz", "https://worker.example.invalid/healthz?private")
	failure, ok := errors.AsType[*healthFailure](err)
	if !ok || !errors.Is(err, ErrHealthResponse) {
		t.Fatalf("health failure: %v", err)
	}
	detail := failure.HealthDetail()
	if strings.Contains(detail, "private") || !strings.Contains(detail, "https://relay.example.invalid/healthz: DNS") ||
		!strings.Contains(detail, "https://worker.example.invalid/healthz: HTTP 503") {
		t.Fatalf("detail: %q", detail)
	}
}
