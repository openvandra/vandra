package node

import (
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"testing"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/app"
)

func TestHTTPSListenerConnections(t *testing.T) {
	for _, change := range []string{"off", "address", "certificate", "close"} {
		t.Run(change, func(t *testing.T) {
			ready := make(chan *httpsManager, 1)
			n := start(t, shortDir(t), func(c *Config) {
				c.hooks = &nodeHooks{httpsReady: func(h app.HTTPS) { ready <- h.(*httpsManager) }}
			})
			m := <-ready
			first := testHTTPSConfig(t)
			cert := writeCertificate(t, first, 1, "first.test")
			setHTTPS(t, m, first)
			// A device on the plain listener outlives changes to the HTTPS one.
			_, plain := pairedListenerDevice(t, n)
			// A second device connects over the HTTPS listener. keywire keeps
			// one connection per device, so this is its only one, reached
			// through the listener under test.
			roots := x509.NewCertPool()
			roots.AddCert(cert)
			tr := &http.Transport{TLSClientConfig: &tls.Config{
				RootCAs: roots, ServerName: "first.test", MinVersion: tls.VersionTLS12,
			}}
			t.Cleanup(tr.CloseIdleConnections)
			kp, err := keywire.GenerateKeypair()
			if err != nil {
				t.Fatal(err)
			}
			previous := http.DefaultClient
			http.DefaultClient = &http.Client{Transport: tr}
			secure := pairAllowedVia(t, n, client(t, n.network, kp), "wss://"+m.Addr().String()+"/ws", renewSecret(t, n))
			http.DefaultClient = previous
			switch change {
			case "off":
				if _, err := m.SetHTTPS("", "", ""); err != nil {
					t.Fatal(err)
				}
			case "address", "certificate":
				second := testHTTPSConfig(t)
				if change == "address" {
					second.Listen = "localhost:0"
				}
				cert = writeCertificate(t, second, 2, "second.test")
				setHTTPS(t, m, second)
				requestHTTPS(t, m.Addr(), cert)
			case "close":
				m.Close()
			}
			if change == "certificate" {
				assertConnectionOpen(t, secure)
				if _, err := m.SetHTTPS("", "", ""); err != nil {
					t.Fatal(err)
				}
			}
			assertConnectionClosed(t, secure)
			assertConnectionOpen(t, plain)
		})
	}
}
