package provideregress

import (
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/provider"
)

func TestModelsCall(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		if request.Method != "GET" || request.RequestURI != "/api/v1/models" || request.Header.Get("Authorization") != "" {
			t.Error("unexpected request")
		}
		writer.Header().Set("Content-Encoding", "gzip")
		compressed := gzip.NewWriter(writer)
		_, _ = io.WriteString(compressed, `{"object":"list","data":[{"id":"model-a","object":"model","owned_by":"fixture"}]}`)
		_ = compressed.Close()
	}))
	defer server.Close()
	dest, err := Parse(server.URL+"/api", true, false)
	if err != nil {
		t.Fatal(err)
	}
	template := provider.EndpointModels()
	digest, err := dest.Digest(template)
	if err != nil {
		t.Fatal(err)
	}
	template.Path = "/v1/messages"
	if _, err := dest.Digest(template); err != ErrDenied {
		t.Fatal("accepted a generating endpoint")
	}
	call := ModelsCall{Entry: dest, Authorize: func(got [32]byte, private bool) bool { return got == digest && !private }}
	if _, err := provider.Models(t.Context(), call); err != ErrDenied {
		t.Fatalf("missing private grant: %v", err)
	}
	call.Authorize = func(got [32]byte, private bool) bool { return got == digest }
	if _, err := call.Fetch(t.Context(), "other"); err != ErrDenied {
		t.Fatal("accepted unknown template")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := provider.Models(ctx, call); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
	ids, err := provider.Models(t.Context(), call)
	if err != nil || !slices.Equal(ids, []string{"model-a"}) || requests.Load() != 1 {
		t.Fatalf("models: %v, %v, requests %d", ids, err, requests.Load())
	}
	granted := call.Authorize
	call.Authorize = func([32]byte, bool) bool { return requests.Load() == 1 }
	if ids, err := provider.Models(t.Context(), call); err != ErrDenied || ids != nil || requests.Load() != 2 {
		t.Fatal("released projection after grant withdrawal")
	}
	call.Authorize = granted
	call.Entry, err = Parse(server.URL, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Models(t.Context(), call); err != ErrDenied {
		t.Fatal("grant survived destination change")
	}
}

func TestAuthorizationBeforeLookup(t *testing.T) {
	dest, err := Parse("https://provider.example", true, false)
	if err != nil {
		t.Fatal(err)
	}
	var queries atomic.Int32
	lookup := func(context.Context, string, string) ([]netip.Addr, error) {
		queries.Add(1)
		return nil, context.DeadlineExceeded
	}
	call := ModelsCall{Entry: dest, Authorize: func(_ [32]byte, private bool) bool { return !private }}
	id := provider.EndpointModels().ID
	if _, err := call.fetch(t.Context(), id, lookup); err != ErrDenied || queries.Load() != 0 {
		t.Fatal("missing private grant must stop resolution")
	}
	call.Authorize = func([32]byte, bool) bool { return true }
	if _, err := call.fetch(t.Context(), id, lookup); err != ErrUnreachable || queries.Load() != 1 {
		t.Fatalf("DNS timeout: %v", err)
	}
}

func TestIgnoresProxyEnvironment(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.RequestURI != "/v1/models" {
			t.Error("received proxy request")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = io.WriteString(w, `{"object":"list","data":[]}`)
	}))
	defer server.Close()
	t.Setenv("HTTP_PROXY", server.URL)
	t.Setenv("HTTPS_PROXY", server.URL)
	t.Setenv("NO_PROXY", "")
	// A literal loopback URL would bypass even an enabled environment proxy.
	lookup := func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}
	_, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	for _, scheme := range []string{"http", "https"} {
		dest, err := Parse(scheme+"://provider.example:"+port, true, true)
		if err != nil {
			t.Fatal(err)
		}
		call := ModelsCall{Entry: dest, Authorize: func([32]byte, bool) bool { return true }}
		ctx, cancel := context.WithCancel(t.Context())
		// Direct HTTPS starts TLS without first sending CONNECT.
		ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{TLSHandshakeStart: cancel})
		_, err = call.fetch(ctx, provider.EndpointModels().ID, lookup)
		cancel()
		if scheme == "http" && err != nil || scheme == "https" && err != context.Canceled {
			t.Fatalf("%s: %v", scheme, err)
		}
	}
}

func TestCancelStreamingModels(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started := make(chan struct{})
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotFirstResponseByte: func() { close(started) }})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"object":"list","data":[`)
		w.(http.Flusher).Flush()
		select {
		case <-started:
			cancel()
		case <-ctx.Done():
		}
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
			t.Error("client left stream open")
		}
	}))
	defer server.Close()
	dest, err := Parse(server.URL, true, false)
	if err != nil {
		t.Fatal(err)
	}
	call := ModelsCall{Entry: dest, Authorize: func([32]byte, bool) bool { return true }}
	if ids, err := provider.Models(ctx, call); err != context.Canceled || ids != nil {
		t.Fatalf("stream cancellation: %v, %v", ids, err)
	}
}

func TestNoRedirect(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		http.Redirect(writer, request, "/other", http.StatusFound)
	}))
	defer server.Close()
	dest, err := Parse(server.URL, true, false)
	if err != nil {
		t.Fatal(err)
	}
	call := ModelsCall{Entry: dest, Authorize: func([32]byte, bool) bool { return true }}
	if _, err := provider.Models(t.Context(), call); err != ErrResponse || requests.Load() != 1 {
		t.Fatal("redirect followed or accepted")
	}
}

func TestResponseLimits(t *testing.T) {
	for _, test := range []struct{ encoding, body string }{
		{"br", `{"data":[]}`},
		{"identity", strings.Repeat(" ", maxRaw) + `{"data":[]}`},
		{"gzip", strings.Repeat(" ", maxDecoded) + `{"data":[]}`},
		{"identity", `{"data":[],"extra":` + strings.Repeat("[", 32) + strings.Repeat("]", 32) + `}`},
	} {
		var body strings.Builder
		if test.encoding == "gzip" {
			compressed := gzip.NewWriter(&body)
			_, _ = io.WriteString(compressed, test.body)
			_ = compressed.Close()
		} else {
			body.WriteString(test.body)
		}
		response := &http.Response{Body: io.NopCloser(strings.NewReader(body.String())), Header: http.Header{"Content-Encoding": {test.encoding}}}
		if _, err := readBody(response, nil); err != ErrResponse {
			t.Fatalf("accepted invalid %s response", test.encoding)
		}
	}
}
