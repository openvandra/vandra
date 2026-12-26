package agentcatalog

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/netroute"
)

func TestFetcherAsksConditionallyAndSendsNothingAboutTheNode(t *testing.T) {
	var asked, notModified atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.URL.RawQuery != "" ||
			r.Header.Get("User-Agent") != userAgent || r.URL.Path != "/-/package/@scope/agent/dist-tags" {
			t.Errorf("request carried more than the source: %v %v", r.URL, r.Header)
		}
		if r.Header.Get("If-None-Match") == `"v1"` {
			notModified.Add(1)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		_, _ = w.Write([]byte(`{"latest":"1.7.0","next":"1.8.0-rc.1"}`))
	}))
	defer srv.Close()
	f := &Fetcher{Client: srv.Client()}
	src := Source{Kind: SourceNPM, URL: srv.URL + "/-/package/@scope/agent/dist-tags", Channel: "latest"}

	got := f.Check(context.Background(), src, "1.6.9")
	if got.Version != "1.7.0" || got.Newer == nil || !*got.Newer || got.Problem != "" {
		t.Fatalf("first check: %v", got)
	}
	got = f.Check(context.Background(), src, "1.7.0")
	if got.Version != "1.7.0" || got.Newer == nil || *got.Newer || notModified.Load() != 1 {
		t.Fatalf("conditional check: %v, 304s %d", got, notModified.Load())
	}
	if got = f.Check(context.Background(), src, "unknown-build"); got.Newer != nil {
		t.Fatalf("uncomparable installed version set newer: %v", got)
	}
}

func TestFetcherRejectsBadAnswersAndBacksOff(t *testing.T) {
	answers := map[string]func(w http.ResponseWriter){
		"/malformed": func(w http.ResponseWriter) { _, _ = w.Write([]byte(`{"version": 7}`)) },
		"/notversion": func(w http.ResponseWriter) {
			_, _ = w.Write([]byte("<html>2.1.0 is not here</html>"))
		},
		"/oversized": func(w http.ResponseWriter) {
			_, _ = w.Write([]byte(`{"version":"1.0.0","pad":"` + strings.Repeat("x", MaxResponse) + `"}`))
		},
		"/error": func(w http.ResponseWriter) { w.WriteHeader(http.StatusBadGateway) },
	}
	var asked atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		answers[r.URL.Path](w)
	}))
	defer srv.Close()
	now := time.Unix(1_000_000, 0)
	f := &Fetcher{Client: srv.Client(), Now: func() time.Time { return now }}

	for path := range answers {
		src := Source{Kind: SourceManifest, URL: srv.URL + path}
		if got := f.Check(context.Background(), src, "1.0.0"); got.Version != "" || got.Problem == "" || got.Newer != nil {
			t.Errorf("%s: %v", path, got)
		}
	}

	src := Source{Kind: SourceManifest, URL: srv.URL + "/error"}
	before := asked.Load()
	if _, err := f.Latest(context.Background(), src); !errors.Is(err, ErrBackingOff) || asked.Load() != before {
		t.Fatalf("asked again while backing off: %v", err)
	}
	now = now.Add(BackoffMin)
	if _, err := f.Latest(context.Background(), src); errors.Is(err, ErrBackingOff) || asked.Load() != before+1 {
		t.Fatalf("did not ask again after backing off: %v", err)
	}
	// The second failure waits twice as long.
	now = now.Add(BackoffMin)
	if _, err := f.Latest(context.Background(), src); !errors.Is(err, ErrBackingOff) {
		t.Fatalf("backoff did not grow: %v", err)
	}
}

func TestFetcherGivesUpOnASlowSource(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)
	f := &Fetcher{Client: srv.Client()}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := f.Latest(ctx, Source{Kind: SourceHomebrew, URL: srv.URL}); err == nil || time.Since(start) > 5*time.Second {
		t.Fatalf("err %v after %v", err, time.Since(start))
	}
}

func TestFetcherRefusesAPlatformTheSourceDoesNotName(t *testing.T) {
	f := &Fetcher{GOOS: "freebsd", GOARCH: "amd64"}
	got := f.Check(context.Background(), agyManifest, "1.0.0")
	if got.Problem != ErrUnsupported.Error() || got.Version != "" {
		t.Fatalf("got %v", got)
	}
}

func TestFetcherReadsEachKindOfSource(t *testing.T) {
	for _, c := range []struct {
		src  Source
		body string
		want string
	}{
		{Source{Kind: SourceHomebrew}, `{"token":"agent","version":"2.1.326,abc"}`, "2.1.326"},
		{Source{Kind: SourceManifest}, "2.1.332\n", "2.1.332"},
		{Source{Kind: SourceManifest}, `{"version":"1.5.19","url":"https://x","sha512":"00"}`, "1.5.19"},
		{Source{Kind: SourceNPM, Channel: "latest"}, `{"alpha":"2.0.0-alpha.1"}`, ""},
	} {
		got, err := parseRelease(c.src, []byte(c.body))
		if got != c.want || (c.want == "") != (err != nil) {
			t.Errorf("%q: %q, %v", c.body, got, err)
		}
	}
}

// A source asked through a proxy that holds the user's proxy login says
// how it failed with the proxy's address alone.
func TestAFailedCheckNeverSaysTheProxyLogin(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	f := &Fetcher{Net: &netroute.Detector{
		Getenv: func(k string) string {
			if k == "HTTPS_PROXY" {
				return "http://user:secret@" + addr
			}
			return ""
		},
		// The proxy answered when found, and is gone by the request.
		Dial: func(context.Context, string, string) (net.Conn, error) {
			c, s := net.Pipe()
			_ = s.Close()
			return c, nil
		},
	}}
	got := f.Check(context.Background(), Source{Kind: SourceNPM, URL: "https://registry.npmjs.org/-/package/agent/dist-tags", Channel: "latest"}, "1.0.0")
	if got.Problem == "" || strings.Contains(got.Problem, "secret") || !strings.Contains(got.Problem, addr) {
		t.Fatalf("problem %q", got.Problem)
	}
}
