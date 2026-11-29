package node

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func writeCertificate(t *testing.T, cfg *HTTPSConfig, serial int64, names ...string) *x509.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: "Test Node"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		DNSNames: names, BasicConstraintsValid: true, IsCA: true,
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	for path, block := range map[string]*pem.Block{
		cfg.CertFile: {Type: "CERTIFICATE", Bytes: der},
		cfg.KeyFile:  {Type: "EC PRIVATE KEY", Bytes: keyDER},
	} {
		if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
			t.Fatal(err)
		}
		mtime := time.Unix(serial, 0)
		if err := os.Chtimes(path, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return cert
}

func testHTTPSConfig(t *testing.T) *HTTPSConfig {
	t.Helper()
	dir := t.TempDir()
	return &HTTPSConfig{Listen: "127.0.0.1:0", CertFile: filepath.Join(dir, "cert.pem"), KeyFile: filepath.Join(dir, "key.pem")}
}

func TestNodeServesHTTPSAndWebSocket(t *testing.T) {
	cfg := testHTTPSConfig(t)
	cert := writeCertificate(t, cfg, 1, "node.test")
	n := start(t, shortDir(t), func(c *Config) { c.HTTPS = cfg })
	var advertised string
	for _, field := range strings.Fields(n.output) {
		if strings.HasPrefix(field, "https://") {
			advertised = field
		}
	}
	u, err := url.Parse(advertised)
	if err != nil || u.Hostname() != "node.test" || u.Port() == "" || u.Port() == "0" {
		t.Fatalf("HTTPS address in %q: %v", n.output, err)
	}
	u.Host = net.JoinHostPort("127.0.0.1", u.Port())
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: "node.test", MinVersion: tls.VersionTLS12}}
	t.Cleanup(tr.CloseIdleConnections)
	client := &http.Client{Transport: tr, Timeout: 5 * time.Second}
	plain := strings.Replace(n.url, "ws://", "http://", 1)
	plain = strings.TrimSuffix(plain, "ws")
	for _, address := range []string{u.String(), plain} {
		resp, err := client.Get(address)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK || string(body) != "ui" {
			t.Fatalf("GET %s: status %d, body %q, err %v", address, resp.StatusCode, body, err)
		}
	}
	oldTLS := &http.Transport{TLSClientConfig: &tls.Config{
		RootCAs: roots, ServerName: "node.test", MinVersion: tls.VersionTLS10, MaxVersion: tls.VersionTLS11,
	}}
	t.Cleanup(oldTLS.CloseIdleConnections)
	if resp, err := (&http.Client{Transport: oldTLS, Timeout: 5 * time.Second}).Get(u.String()); err == nil {
		_ = resp.Body.Close()
		t.Fatal("accepted TLS below version 1.2")
	}
	u.Scheme, u.Path = "wss", "/ws"
	ws, _, err := websocket.Dial(ctx(t), u.String(), &websocket.DialOptions{
		HTTPClient: client, Subprotocols: []string{"keywire.v1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if ws.Subprotocol() != "keywire.v1" {
		t.Errorf("subprotocol = %q", ws.Subprotocol())
	}
	_ = ws.CloseNow()
	n.stop()
	u.Scheme, u.Path = "https", "/"
	for _, address := range []string{u.String(), plain} {
		if resp, err := client.Get(address); err == nil {
			_ = resp.Body.Close()
			t.Fatalf("listener still serves %s after shutdown", address)
		}
	}
}

func TestInviteBases(t *testing.T) {
	for _, tc := range []struct {
		name, plain string
		port        int
		names       []string
		want        []string
	}{
		{"plain", "127.0.0.1:7878", 0, nil, []string{"http://127.0.0.1:7878/"}},
		{"wildcard skipped", "127.0.0.1:7878", 7443, []string{"*.test", "node.test", "other.test"}, []string{"http://127.0.0.1:7878/", "https://node.test:7443/"}},
		{"only wildcard", "127.0.0.1:7878", 7443, []string{"*.test"}, []string{"http://127.0.0.1:7878/"}},
		{"no DNS SAN", "127.0.0.1:7878", 7443, nil, []string{"http://127.0.0.1:7878/"}},
		{"default TLS port", "127.0.0.1:7878", 443, []string{"node.test"}, []string{"http://127.0.0.1:7878/", "https://node.test/"}},
		{"IPv6", "[::1]:7878", 7443, []string{"node.test"}, []string{"http://[::1]:7878/", "https://node.test:7443/"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plain, err := net.ResolveTCPAddr("tcp", tc.plain)
			if err != nil {
				t.Fatal(err)
			}
			var secureURL string
			if tc.port != 0 {
				secureURL = httpsInviteBase(&net.TCPAddr{IP: net.IPv4zero, Port: tc.port}, tc.names)
			}
			if got := inviteBases(plain, secureURL, nil, nil); !slices.Equal(got, tc.want) {
				t.Fatalf("bases = %v, want %v", got, tc.want)
			}
			lan := []string{"http://10.0.0.1:7878/", "http://[fd00::1]:7878/"}
			want := append(slices.Clone(tc.want), lan...)
			if got := inviteBases(plain, secureURL, nil, lan); !slices.Equal(got, want) {
				t.Fatalf("LAN bases = %v, want %v", got, want)
			}
		})
	}
}

func TestInviteBasesOfferThePublicNamesSet(t *testing.T) {
	plain := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 7878}
	got := inviteBases(plain, "https://node.test/",
		[]string{"wss://node.test/ws", "ws://box.example:8080/ws", "wss://relay.example/other"},
		[]string{"http://10.0.0.1:7878/"})
	want := []string{"http://127.0.0.1:7878/", "https://node.test/", "http://box.example:8080/", "http://10.0.0.1:7878/"}
	if !slices.Equal(got, want) {
		t.Fatalf("bases = %v, want %v", got, want)
	}
}
