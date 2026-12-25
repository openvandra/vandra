package app

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
)

var (
	pngIcon = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	icoIcon = []byte{0, 0, 1, 0, 1, 0, 16, 16}
)

// siteFavicons serves example.com from site, counting its requests.
func siteFavicons(t *testing.T, site http.HandlerFunc) (*favicons, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		site(w, r)
	}))
	t.Cleanup(srv.Close)
	client := srv.Client()
	client.Transport.(*http.Transport).DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}
	dir := t.TempDir()
	f := newFavicons(func() string { return dir })
	f.client = client
	return f, &hits
}

func readFavicon(t *testing.T, f *favicons, host string) []byte {
	t.Helper()
	data, ok, err := f.ReadBlob(t.Context(), keywire.Peer{}, faviconPrefix+host, nil)
	if err != nil || ok != (len(data) > 0) {
		t.Fatalf("read %s: %d bytes, ok %v, %v", host, len(data), ok, err)
	}
	return data
}

func TestFaviconNamedByThePageIsReadOnce(t *testing.T) {
	f, hits := siteFavicons(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			_, _ = w.Write([]byte(`<html><head>
<link rel="icon" type="image/svg+xml" href="/i.svg">
<link rel="apple-touch-icon" href="/touch.png">
<link rel="icon" sizes="32x32" href="/big.png">
<link rel="shortcut icon" href="/small.png">
</head><body><link rel="icon" href="/late.png"></body></html>`))
		case "/big.png":
			_, _ = w.Write(make([]byte, maxFavicon+1))
		case "/small.png":
			_, _ = w.Write(pngIcon)
		default:
			t.Errorf("asked for %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})
	if got := readFavicon(t, f, "example.com"); string(got) != string(pngIcon) {
		t.Fatalf("icon %q", got)
	}
	n := hits.Load()
	if got := readFavicon(t, f, "example.com"); string(got) != string(pngIcon) || hits.Load() != n {
		t.Fatalf("read again: %q, %d requests after %d", got, hits.Load(), n)
	}
}

func TestSiteWithoutAnIconIsAskedAgainOnlyLater(t *testing.T) {
	var ico atomic.Bool
	f, hits := siteFavicons(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/favicon.ico" && ico.Load() {
			_, _ = w.Write(icoIcon)
			return
		}
		// A page, not a picture, where the icon should be.
		_, _ = w.Write([]byte("<html><body>Not found</body></html>"))
	})
	now := time.Now()
	f.now = func() time.Time { return now }
	if got := readFavicon(t, f, "example.com"); got != nil {
		t.Fatalf("icon %q", got)
	}
	n := hits.Load()
	ico.Store(true)
	if readFavicon(t, f, "example.com"); hits.Load() != n {
		t.Fatal("a site without an icon was asked again at once")
	}
	now = now.Add(faviconMissing + time.Minute)
	if got := readFavicon(t, f, "example.com"); string(got) != string(icoIcon) {
		t.Fatalf("later: %q", got)
	}
}

func TestFaviconsReachOnlyPublicSites(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("a loopback address was reached")
		_, _ = w.Write(pngIcon)
	}))
	t.Cleanup(srv.Close)
	f := newFavicons(func() string { return t.TempDir() })
	if _, _, err := f.get(t.Context(), srv.URL+"/favicon.ico", maxFavicon); err == nil {
		t.Fatal("read from loopback")
	}
	for ip, public := range map[string]bool{
		"93.184.216.34": true, "2606:4700::1": true,
		"127.0.0.1": false, "10.1.2.3": false, "192.168.1.1": false, "172.16.0.1": false,
		"100.100.1.1": false, "169.254.169.254": false, "0.0.0.0": false, "::1": false,
		"fd00::1": false, "fe80::1": false, "224.0.0.1": false,
	} {
		if publicIP(net.ParseIP(ip)) != public {
			t.Errorf("%s public: %v", ip, !public)
		}
	}
	for _, name := range []string{"../etc", "a/b", "Example.com", "example.com/x", "", "a b", strings.Repeat("a", 64) + ".com"} {
		if data, ok, err := f.ReadBlob(t.Context(), keywire.Peer{}, faviconPrefix+name, nil); ok || data != nil || err != nil {
			t.Errorf("%q served", name)
		}
	}
}
