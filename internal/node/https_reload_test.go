package node

import (
	"bytes"
	"crypto/tls"
	"io"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCertificateReload(t *testing.T) {
	cfg := testHTTPSConfig(t)
	writeCertificate(t, cfg, 1, "node.test")
	var logs bytes.Buffer
	r, err := newCertificateReloader(cfg, slog.New(slog.NewTextHandler(&logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	r.interval = time.Hour
	first, err := r.getCertificate(nil)
	if err != nil || first.Leaf.SerialNumber.Int64() != 1 {
		t.Fatalf("initial certificate: %v, %v", first, err)
	}
	writeCertificate(t, cfg, 2, "node.test")
	if got, _ := r.getCertificate(nil); got != first {
		t.Fatal("checked files before the interval elapsed")
	}
	r.interval = 0
	second, err := r.getCertificate(nil)
	if err != nil || second.Leaf.SerialNumber.Int64() != 2 {
		t.Fatalf("renewed certificate: %v, %v", second, err)
	}
	for _, path := range []string{cfg.CertFile, cfg.KeyFile} {
		good, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("broken renewal"), 0o600); err != nil {
			t.Fatal(err)
		}
		for range 3 {
			if got, err := r.getCertificate(nil); got != second || err != nil {
				t.Fatalf("lost last good certificate: %v, %v", got, err)
			}
		}
		if got := strings.Count(logs.String(), "reload HTTPS certificate failed"); got != 1 {
			t.Fatalf("logged unchanged failure %d times", got)
		}
		if err := os.WriteFile(path, good, 0o600); err != nil {
			t.Fatal(err)
		}
		second, err = r.getCertificate(nil)
		if err != nil || second.Leaf.SerialNumber.Int64() != 2 {
			t.Fatalf("restored certificate: %v, %v", second, err)
		}
		logs.Reset()
	}
	if err := os.Remove(cfg.KeyFile); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if got, err := r.getCertificate(nil); got != second || err != nil {
			t.Fatalf("lost certificate with missing key: %v, %v", got, err)
		}
	}
	if got := strings.Count(logs.String(), "reload HTTPS certificate failed"); got != 1 {
		t.Fatalf("logged missing key %d times", got)
	}
	writeCertificate(t, cfg, 3, "node.test")
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			cert, err := r.getCertificate(&tls.ClientHelloInfo{})
			if err != nil || cert.Leaf.SerialNumber.Int64() != 3 {
				t.Errorf("concurrent renewal: %v, %v", cert, err)
			}
		})
	}
	wg.Wait()
}

func TestCertificateStateDetectsMtimeAndSize(t *testing.T) {
	cfg := testHTTPSConfig(t)
	writeCertificate(t, cfg, 1, "node.test")
	before := certificateState(cfg.CertFile)
	mtime := before.mtime.Add(time.Second)
	if err := os.Chtimes(cfg.CertFile, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	after := certificateState(cfg.CertFile)
	if after == before || after.size != before.size {
		t.Fatal("mtime change was not detected independently of size")
	}
	if err := os.WriteFile(cfg.CertFile, []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(cfg.CertFile, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	if got := certificateState(cfg.CertFile); got == after || got.mtime != after.mtime {
		t.Fatal("size change was not detected independently of mtime")
	}
}

func TestCertificateRejectsBadInitialFiles(t *testing.T) {
	for _, kind := range []string{"missing", "garbage", "mismatched key"} {
		t.Run(kind, func(t *testing.T) {
			cfg := testHTTPSConfig(t)
			switch kind {
			case "garbage":
				for _, path := range []string{cfg.CertFile, cfg.KeyFile} {
					if err := os.WriteFile(path, []byte("garbage"), 0o600); err != nil {
						t.Fatal(err)
					}
				}
			case "mismatched key":
				writeCertificate(t, cfg, 1, "node.test")
				other := testHTTPSConfig(t)
				writeCertificate(t, other, 2, "node.test")
				cfg.KeyFile = other.KeyFile
			}
			_, err := newCertificateReloader(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
			if err == nil || !strings.Contains(err.Error(), "load HTTPS certificate") {
				t.Fatalf("bad initial certificate: %v", err)
			}
		})
	}
}

func TestCertificateReloadNotifiesOutsideLock(t *testing.T) {
	cfg := testHTTPSConfig(t)
	writeCertificate(t, cfg, 1, "first.test")
	r, err := newCertificateReloader(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	r.interval = 0
	type state struct{ url, err string }
	changes := make(chan state, 1)
	r.onChange = func() {
		url, err := r.info(&net.TCPAddr{Port: 7443})
		changes <- state{url, err}
	}
	reload := func() {
		t.Helper()
		done := make(chan struct{})
		go func() {
			_, _ = r.getCertificate(nil)
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("reload callback could not read certificate state")
		}
	}
	next := func() state {
		t.Helper()
		select {
		case got := <-changes:
			return got
		default:
			t.Fatal("reload did not publish changed state")
			return state{}
		}
	}
	writeCertificate(t, cfg, 2, "second.test")
	reload()
	if got := next(); got.url != "https://second.test:7443/" || got.err != "" {
		t.Fatalf("renewed state: %+v", got)
	}
	if err := os.Remove(cfg.KeyFile); err != nil {
		t.Fatal(err)
	}
	reload()
	if got := next(); got.url != "https://second.test:7443/" || !strings.Contains(got.err, "reload HTTPS certificate") {
		t.Fatalf("failed renewal state: %+v", got)
	}
	reload()
	select {
	case got := <-changes:
		t.Fatalf("unchanged failure republished: %+v", got)
	default:
	}
	writeCertificate(t, cfg, 3, "second.test")
	reload()
	if got := next(); got.err != "" {
		t.Fatalf("recovered state: %+v", got)
	}
}
