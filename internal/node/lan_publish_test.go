package node

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/coder/websocket"
)

func TestLANInvitesFollowRuntimeChanges(t *testing.T) {
	ready := make(chan app.LAN, 1)
	var devices app.Devices
	var manager *lanManager
	network := &lanTestNetwork{
		addresses: parseLANAddresses("10.0.0.1", "fe80::1%test0"),
		hostName:  "example-mac", resolved: parseLANAddresses("10.0.0.1"),
	}
	p := &lanPublications{}
	n := start(t, shortDir(t), func(c *Config) {
		c.hooks = &nodeHooks{
			ready:    func(d app.Devices) { devices = d },
			lan:      p.publish,
			lanReady: func(l app.LAN) { ready <- l },
			lanSetup: func(m *lanManager) {
				m.addresses, m.listen = network.source, network.listen
				m.name, m.resolve = network.name, network.resolve
				manager = m
			},
		}
	})
	lan := <-ready
	if info, count := p.snapshot(); info.Enabled || info.Error != "" || count != 1 {
		t.Fatalf("startup publication: %+v (%d)", info, count)
	}
	info, err := lan.SetLAN(true)
	if err != nil {
		t.Fatal(err)
	}
	plain := strings.TrimSuffix(strings.Replace(n.url, "ws://", "http://", 1), "ws")
	_, port, _ := net.SplitHostPort(strings.TrimSuffix(strings.TrimPrefix(plain, "http://"), "/"))
	wantURL := "http://10.0.0.1:" + port + "/"
	wantNameURL := "http://example-mac.local:" + port + "/"
	if !slices.Equal(info.URLs, []string{wantNameURL, wantURL}) {
		t.Fatalf("URLs did not use main listener port: %v", info.URLs)
	}
	links, _, _, err := devices.Invite()
	if err != nil || len(links) != 4 || !strings.HasPrefix(links[0], plain+"#/networks/") ||
		!strings.HasPrefix(links[1], wantNameURL+"#/networks/") || !strings.HasPrefix(links[2], wantURL+"#/networks/") {
		t.Fatalf("LAN invite links: %v, %v", links, err)
	}
	s := lanServers(manager)[netip.MustParseAddr("10.0.0.1")]
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get("http://" + s.listener.Addr().String() + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK || string(body) != "ui" {
		t.Fatalf("LAN web client: %d %q, %v", resp.StatusCode, body, err)
	}
	ws, _, err := websocket.Dial(ctx(t), "ws://"+s.listener.Addr().String()+"/ws", &websocket.DialOptions{Subprotocols: []string{"keywire.v1"}})
	if err != nil {
		t.Fatal(err)
	}
	if ws.Subprotocol() != "keywire.v1" {
		t.Errorf("LAN subprotocol = %q", ws.Subprotocol())
	}
	_ = ws.CloseNow()
	if _, err := lan.SetLAN(false); err != nil {
		t.Fatal(err)
	}
	links, _, _, err = devices.Invite()
	if err != nil || len(links) != 2 {
		t.Fatalf("off invite links: %v, %v", links, err)
	}
	if _, err := lan.SetLAN(true); err != nil {
		t.Fatal(err)
	}
	servers := lanServers(manager)
	n.stop()
	for _, s := range servers {
		assertHTTPSClosed(t, s.listener.Addr())
	}
}

func TestNodeStartsHTTPWithBrokenLAN(t *testing.T) {
	for _, kind := range []string{"bind", "garbled"} {
		t.Run(kind, func(t *testing.T) {
			dir := shortDir(t)
			if err := saveLAN(dir, true); err != nil {
				t.Fatal(err)
			}
			if kind == "garbled" {
				if err := os.WriteFile(filepath.Join(dir, "lan.json"), []byte("broken"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			p := &lanPublications{}
			start(t, dir, func(c *Config) {
				c.hooks = &nodeHooks{lan: p.publish, lanSetup: func(m *lanManager) {
					network := &lanTestNetwork{addresses: parseLANAddresses("10.0.0.1"), fail: true}
					m.addresses, m.listen = network.source, network.listen
					m.name, m.resolve = network.name, network.resolve
				}}
			})
			if info, count := p.snapshot(); info.Error == "" || len(info.URLs) != 0 || info.Fixed || count != 1 {
				t.Fatalf("startup failure: %+v (%d)", info, count)
			}
		})
	}
}

func TestNodeRejectsFixedLANBindFailure(t *testing.T) {
	network := &lanTestNetwork{addresses: parseLANAddresses("10.0.0.1"), fail: true}
	err := Run(context.Background(), Config{
		Dir: shortDir(t), Listen: "127.0.0.1:0", LAN: true,
		Web: fstest.MapFS{}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		hooks: &nodeHooks{lanSetup: func(m *lanManager) {
			m.addresses, m.listen = network.source, network.listen
			m.name, m.resolve = network.name, network.resolve
		}},
	})
	if err == nil || !strings.Contains(err.Error(), "no LAN address could be bound") {
		t.Fatalf("fixed LAN bind failure: %v", err)
	}
}
