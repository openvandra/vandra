package node

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

type httpsPublications struct {
	mu     sync.Mutex
	latest app.HTTPSInfo
	count  int
}

func (p *httpsPublications) publish(info app.HTTPSInfo) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.latest = info
	p.count++
}

func (p *httpsPublications) snapshot() (app.HTTPSInfo, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.latest, p.count
}

func testHTTPSManager(t *testing.T, dir string, publish func(app.HTTPSInfo)) *httpsManager {
	t.Helper()
	m := newHTTPSManager(t.Context(), dir, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Context().Value(httpsContextKey{}) != "node" {
			t.Error("missing Node base context")
		}
		_, _ = io.WriteString(w, "ui")
	}), slog.New(slog.NewTextHandler(io.Discard, nil)), publish)
	m.ctx = context.WithValue(m.ctx, httpsContextKey{}, "node")
	t.Cleanup(m.Close)
	return m
}

type httpsContextKey struct{}

func requestHTTPS(t *testing.T, addr net.Addr, cert *x509.Certificate) {
	t.Helper()
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	tr := &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{
		RootCAs: roots, ServerName: cert.DNSNames[0], MinVersion: tls.VersionTLS12,
	}}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 5 * time.Second}
	resp, err := client.Get("https://" + addr.String() + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil || string(body) != "ui" || resp.StatusCode != http.StatusOK {
		t.Fatalf("TLS response: status %d, body %q, err %v", resp.StatusCode, body, err)
	}
	if got := resp.TLS.PeerCertificates[0].SerialNumber; got.Cmp(cert.SerialNumber) != 0 {
		t.Fatalf("served certificate %s, want %s", got, cert.SerialNumber)
	}
}

func assertHTTPSClosed(t *testing.T, addr net.Addr) {
	t.Helper()
	c, err := net.DialTimeout("tcp", addr.String(), time.Second)
	if err == nil {
		_ = c.Close()
		t.Fatalf("old listener %s is still open", addr)
	}
}

func setHTTPS(t *testing.T, m *httpsManager, cfg *HTTPSConfig) app.HTTPSInfo {
	t.Helper()
	info, err := m.SetHTTPS(cfg.Listen, cfg.CertFile, cfg.KeyFile)
	if err != nil {
		t.Fatal(err)
	}
	if info.Listen != cfg.Listen || info.CertFile != cfg.CertFile || info.KeyFile != cfg.KeyFile || info.Error != "" || info.URL == "" {
		t.Fatalf("HTTPS info = %+v", info)
	}
	return info
}

func TestHTTPSManagerSetReplaceOff(t *testing.T) {
	p := &httpsPublications{}
	m := testHTTPSManager(t, t.TempDir(), p.publish)
	first := testHTTPSConfig(t)
	cert := writeCertificate(t, first, 1, "first.test")
	setHTTPS(t, m, first)
	old := m.Addr()
	requestHTTPS(t, old, cert)
	second := testHTTPSConfig(t)
	second.Listen = "localhost:0"
	cert = writeCertificate(t, second, 2, "second.test")
	setHTTPS(t, m, second)
	requestHTTPS(t, m.Addr(), cert)
	assertHTTPSClosed(t, old)
	old = m.Addr()
	info, err := m.SetHTTPS("", "ignored", "ignored")
	if err != nil || info != (app.HTTPSInfo{}) || m.Addr() != nil {
		t.Fatalf("off: %+v, %v", info, err)
	}
	assertHTTPSClosed(t, old)
	if published, count := p.snapshot(); published != info || count != 3 {
		t.Fatalf("published %+v (%d changes)", published, count)
	}
	saved, err := loadHTTPS(m.dir)
	if err != nil || saved != (HTTPSConfig{}) {
		t.Fatalf("saved off state: %+v, %v", saved, err)
	}
	m.Close()
	if _, err := m.SetHTTPS(first.Listen, first.CertFile, first.KeyFile); err == nil {
		t.Fatal("enabled HTTPS after Close")
	}
}

func TestHTTPSManagerRejectsBadReplacement(t *testing.T) {
	for _, kind := range []string{"missing certificate", "mismatched key", "missing key", "port taken"} {
		t.Run(kind, func(t *testing.T) {
			p := &httpsPublications{}
			m := testHTTPSManager(t, t.TempDir(), p.publish)
			first := testHTTPSConfig(t)
			cert := writeCertificate(t, first, 1, "first.test")
			before := setHTTPS(t, m, first)
			addr := m.Addr()
			bad := testHTTPSConfig(t)
			writeCertificate(t, bad, 2, "second.test")
			switch kind {
			case "missing certificate":
				bad.CertFile = filepath.Join(t.TempDir(), "missing.pem")
			case "mismatched key":
				bad.KeyFile = first.KeyFile
			case "missing key":
				bad.KeyFile = ""
			case "port taken":
				ln, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = ln.Close() }()
				bad.Listen = ln.Addr().String()
			}
			info, err := m.SetHTTPS(bad.Listen, bad.CertFile, bad.KeyFile)
			if err == nil || info != before {
				t.Fatalf("failed replacement: %+v, %v", info, err)
			}
			requestHTTPS(t, addr, cert)
			saved, err := loadHTTPS(m.dir)
			if err != nil || saved != *first {
				t.Fatalf("replacement changed disk: %+v, %v", saved, err)
			}
			if published, count := p.snapshot(); published != before || count != 2 {
				t.Fatalf("failed change publication: %+v (%d)", published, count)
			}
		})
	}
}

func TestHTTPSManagerSameAddress(t *testing.T) {
	m := testHTTPSManager(t, t.TempDir(), nil)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := ln.Addr().String()
	_ = ln.Close()
	first, second := testHTTPSConfig(t), testHTTPSConfig(t)
	first.Listen, second.Listen = address, address
	cert := writeCertificate(t, first, 1, "first.test")
	setHTTPS(t, m, first)
	requestHTTPS(t, m.Addr(), cert)
	cert = writeCertificate(t, second, 2, "second.test")
	setHTTPS(t, m, second)
	if m.Addr().String() != address {
		t.Fatalf("address changed: %s", m.Addr())
	}
	requestHTTPS(t, m.Addr(), cert)
}

func TestHTTPSManagerFixed(t *testing.T) {
	dir := t.TempDir()
	// Flags ignore an unreadable saved setting and must never overwrite it.
	path := filepath.Join(dir, "https.json")
	if err := os.WriteFile(path, []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := testHTTPSManager(t, dir, nil)
	cfg := testHTTPSConfig(t)
	cert := writeCertificate(t, cfg, 1, "fixed.test")
	if err := m.start(cfg); err != nil {
		t.Fatal(err)
	}
	before := m.Info()
	info, err := m.SetHTTPS("", "", "")
	if !errors.Is(err, app.ErrHTTPSFixed) || !info.Fixed || info != before {
		t.Fatalf("fixed: %+v, %v", info, err)
	}
	requestHTTPS(t, m.Addr(), cert)
	b, err := os.ReadFile(path)
	if err != nil || string(b) != "broken" {
		t.Fatalf("fixed overwrote settings: %q, %v", b, err)
	}
}

func TestHTTPSManagerConcurrentSets(t *testing.T) {
	m := testHTTPSManager(t, t.TempDir(), nil)
	cfg := testHTTPSConfig(t)
	cert := writeCertificate(t, cfg, 1, "node.test")
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			var err error
			if i%3 == 0 {
				_, err = m.SetHTTPS("", "", "")
			} else {
				_, err = m.SetHTTPS(cfg.Listen, cfg.CertFile, cfg.KeyFile)
			}
			if err != nil {
				t.Error(err)
			}
			_ = m.Info()
			_ = m.Addr()
		})
	}
	wg.Wait()
	setHTTPS(t, m, cfg)
	requestHTTPS(t, m.Addr(), cert)
	saved, err := loadHTTPS(m.dir)
	if err != nil || saved != *cfg {
		t.Fatalf("final saved settings: %+v, %v", saved, err)
	}
}

func TestHTTPSManagerServeFailure(t *testing.T) {
	p := &httpsPublications{}
	m := testHTTPSManager(t, t.TempDir(), p.publish)
	cfg := testHTTPSConfig(t)
	cert := writeCertificate(t, cfg, 1, "node.test")
	setHTTPS(t, m, cfg)
	requestHTTPS(t, m.Addr(), cert)
	m.mu.Lock()
	s := m.server
	m.mu.Unlock()
	if err := s.listener.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.done:
	case <-time.After(5 * time.Second):
		t.Fatal("serve failure did not finish")
	}
	info, _ := p.snapshot()
	if info.Listen != cfg.Listen || info.URL != "" || !strings.Contains(info.Error, "serve HTTPS") {
		t.Fatalf("serve failure publication: %+v", info)
	}
	setHTTPS(t, m, cfg)
	requestHTTPS(t, m.Addr(), cert)
}
