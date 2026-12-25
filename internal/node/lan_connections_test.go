package node

import (
	"net/netip"
	"testing"
	"time"

	"github.com/openvandra/keywire/go"
)

func TestLANListenerConnections(t *testing.T) {
	for _, change := range []string{"off", "rescan", "close"} {
		t.Run(change, func(t *testing.T) {
			network := &lanTestNetwork{addresses: parseLANAddresses("10.0.0.1", "192.168.1.2")}
			ready := make(chan *lanManager, 1)
			n := start(t, shortDir(t), func(c *Config) {
				c.hooks = &nodeHooks{lanSetup: func(m *lanManager) {
					m.addresses, m.listen = network.source, network.listen
					m.name, m.resolve = network.name, network.resolve
					m.debounce, m.pollInterval, m.fallbackInterval = time.Hour, time.Hour, time.Hour
					ready <- m
				}}
			})
			m := <-ready
			if _, err := m.SetLAN(true); err != nil {
				t.Fatal(err)
			}
			// A device on the plain listener outlives LAN changes. Each LAN
			// address carries its own device, so closing one listener drops
			// only its device: keywire keeps one connection per device.
			_, plain := pairedListenerDevice(t, n)
			servers := lanServers(m)
			first := servers[netip.MustParseAddr("10.0.0.1")]
			lanKP, err := keywire.GenerateKeypair()
			if err != nil {
				t.Fatal(err)
			}
			lan := pairAllowedVia(t, n, client(t, n.network, lanKP), "ws://"+first.listener.Addr().String()+"/ws", renewSecret(t, n))
			second := servers[netip.MustParseAddr("192.168.1.2")]
			otherKP, err := keywire.GenerateKeypair()
			if err != nil {
				t.Fatal(err)
			}
			other := pairAllowedVia(t, n, client(t, n.network, otherKP), "ws://"+second.listener.Addr().String()+"/ws", renewSecret(t, n))
			switch change {
			case "off":
				if _, err := m.SetLAN(false); err != nil {
					t.Fatal(err)
				}
			case "rescan":
				network.set("192.168.1.2")
				m.rescan()
			case "close":
				m.Close()
			}
			assertConnectionClosed(t, lan)
			if change == "rescan" {
				assertConnectionOpen(t, other)
			} else {
				assertConnectionClosed(t, other)
			}
			assertConnectionOpen(t, plain)
		})
	}
}
