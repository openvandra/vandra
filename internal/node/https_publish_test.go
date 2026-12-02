package node

import (
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app"
)

func TestHTTPSReloadPublishesCurrentInfo(t *testing.T) {
	p := &httpsPublications{}
	m := testHTTPSManager(t, t.TempDir(), p.publish)
	cfg := testHTTPSConfig(t)
	cert := writeCertificate(t, cfg, 1, "first.test")
	setHTTPS(t, m, cfg)
	m.mu.Lock()
	r := m.server.reloader
	m.mu.Unlock()
	r.mu.Lock()
	r.interval = 0
	r.mu.Unlock()
	requestHTTPS(t, m.Addr(), cert)
	cert = writeCertificate(t, cfg, 2, "second.test")
	requestHTTPS(t, m.Addr(), cert)
	info, count := p.snapshot()
	if !strings.Contains(info.URL, "second.test:") || info.Error != "" || count != 2 {
		t.Fatalf("renewal publication: %+v (%d)", info, count)
	}
	if err := os.WriteFile(cfg.KeyFile, []byte("broken renewal"), 0o600); err != nil {
		t.Fatal(err)
	}
	requestHTTPS(t, m.Addr(), cert)
	info, count = p.snapshot()
	if !strings.Contains(info.URL, "second.test:") || !strings.Contains(info.Error, "reload HTTPS certificate") || count != 3 {
		t.Fatalf("failed renewal publication: %+v (%d)", info, count)
	}
	requestHTTPS(t, m.Addr(), cert)
	if _, count := p.snapshot(); count != 3 {
		t.Fatalf("unchanged failure republished %d times", count)
	}
	cert = writeCertificate(t, cfg, 3, "second.test")
	requestHTTPS(t, m.Addr(), cert)
	if info, count := p.snapshot(); info.Error != "" || count != 4 {
		t.Fatalf("recovery publication: %+v (%d)", info, count)
	}
	writeCertificate(t, cfg, 4, "*.test")
	// Inspect via the reloader because a wildcard alone has no invite hostname.
	if _, err := r.getCertificate(nil); err != nil {
		t.Fatal(err)
	}
	if info, _ := p.snapshot(); info.URL != "" || info.Error != "" {
		t.Fatalf("wildcard publication: %+v", info)
	}
}

func TestHTTPSInvitesFollowRuntimeChanges(t *testing.T) {
	ready := make(chan app.HTTPS, 1)
	var devices app.Devices
	n := start(t, shortDir(t), func(c *Config) {
		c.hooks = &nodeHooks{
			ready:      func(d app.Devices) { devices = d },
			httpsReady: func(h app.HTTPS) { ready <- h },
		}
	})
	https := <-ready
	assertLinks := func(wantURL string) {
		t.Helper()
		links, _, _, err := devices.Invite()
		wantCount := 1
		if wantURL != "" {
			wantCount = 3
		}
		if err != nil || len(links) != wantCount {
			t.Fatalf("invite links: %v, %v", links, err)
		}
		if !strings.HasPrefix(links[0], strings.TrimSuffix(strings.Replace(n.url, "ws://", "http://", 1), "ws")+"#/networks/") {
			t.Fatalf("plain invite changed: %v", links)
		}
		if wantURL != "" && !strings.HasPrefix(links[1], wantURL+"#/networks/") {
			t.Fatalf("HTTPS invite: %v, want %s", links, wantURL)
		}
	}
	assertLinks("")
	for _, name := range []string{"first.test", "second.test"} {
		cfg := testHTTPSConfig(t)
		writeCertificate(t, cfg, 1, name)
		info, err := https.SetHTTPS(cfg.Listen, cfg.CertFile, cfg.KeyFile)
		if err != nil {
			t.Fatal(err)
		}
		assertLinks(info.URL)
	}
	if _, err := https.SetHTTPS("", "", ""); err != nil {
		t.Fatal(err)
	}
	assertLinks("")
}

func TestNodeStartsHTTPWithBrokenHTTPS(t *testing.T) {
	for _, kind := range []string{"missing certificate", "garbled", "port taken"} {
		t.Run(kind, func(t *testing.T) {
			dir := shortDir(t)
			cfg := HTTPSConfig{Listen: "127.0.0.1:0", CertFile: filepath.Join(dir, "missing-cert.pem"), KeyFile: filepath.Join(dir, "missing-key.pem")}
			if kind == "port taken" {
				good := testHTTPSConfig(t)
				writeCertificate(t, good, 1, "node.test")
				ln, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = ln.Close() }()
				cfg = *good
				cfg.Listen = ln.Addr().String()
			}
			if err := saveHTTPS(dir, cfg); err != nil {
				t.Fatal(err)
			}
			if kind == "garbled" {
				if err := os.WriteFile(filepath.Join(dir, "https.json"), []byte("broken"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			p := &httpsPublications{}
			ready := make(chan app.HTTPS, 1)
			n := start(t, dir, func(c *Config) { c.hooks = &nodeHooks{https: p.publish, httpsReady: func(h app.HTTPS) { ready <- h }} })
			https := <-ready
			info, count := p.snapshot()
			if info.Error == "" || info.URL != "" || info.Fixed || count != 1 {
				t.Fatalf("startup info: %+v (%d)", info, count)
			}
			if kind != "garbled" && (info.Listen != cfg.Listen || info.CertFile != cfg.CertFile || info.KeyFile != cfg.KeyFile) {
				t.Fatalf("lost failed setting: %+v", info)
			}
			client := &http.Client{Timeout: 5 * time.Second}
			resp, err := client.Get(strings.TrimSuffix(strings.Replace(n.url, "ws://", "http://", 1), "ws"))
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if err != nil || string(body) != "ui" {
				t.Fatalf("HTTP response: %q, %v", body, err)
			}
			if _, err := https.SetHTTPS("", "", ""); err != nil {
				t.Fatal(err)
			}
			if info, _ := p.snapshot(); info != (app.HTTPSInfo{}) {
				t.Fatalf("off did not clear startup error: %+v", info)
			}
		})
	}
}
