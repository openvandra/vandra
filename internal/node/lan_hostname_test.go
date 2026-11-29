package node

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestLANHostNameValidation(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{"example-mac", "example-mac"},
		{"EXAMPLE-Mac", "example-mac"},
		{"a", "a"},
		{"123", "123"},
		{strings.Repeat("a", 63), strings.Repeat("a", 63)},
		{strings.Repeat("a", 64), ""},
		{"example_mac", ""},
		{"example.local", ""},
		{"-example", ""},
		{"example-", ""},
		{"", ""},
		{"exämple", ""},
		{" example ", ""},
		{"example/path", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, n := testLANHostManager(t, nil)
			n.hostName = tc.name
			n.resolved = parseLANAddresses("10.0.0.1")
			calls := 0
			m.resolve = func(ctx context.Context, network, host string) ([]netip.Addr, error) {
				calls++
				if network != "ip" || host != tc.want+".local" {
					t.Fatalf("lookup: %s %q", network, host)
				}
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) > 500*time.Millisecond {
					t.Fatal("lookup has no bounded deadline")
				}
				return n.resolve(ctx, network, host)
			}
			info, err := m.SetLAN(true)
			if err != nil {
				t.Fatal(err)
			}
			want := []string{"http://10.0.0.1:7878/"}
			if tc.want != "" {
				want = append([]string{"http://" + tc.want + ".local:7878/"}, want...)
			}
			if !slices.Equal(info.URLs, want) || calls != len(want)-1 {
				t.Fatalf("URLs = %v, lookups = %d; want %v", info.URLs, calls, want)
			}
		})
	}
}

func TestLANHostNameOmission(t *testing.T) {
	for _, failure := range []string{"name source", "resolver", "no answers", "different address", "unbound address"} {
		t.Run(failure, func(t *testing.T) {
			m, n := testLANHostManager(t, nil)
			n.set("192.168.1.20")
			n.hostName = "example-mac"
			n.resolved = parseLANAddresses("192.168.1.20")
			switch failure {
			case "name source":
				m.name = func(context.Context) (string, error) {
					return "example-mac", errors.New("synthetic name failure")
				}
				m.resolve = func(context.Context, string, string) ([]netip.Addr, error) {
					t.Fatal("resolved after name source failure")
					return nil, nil
				}
			case "resolver":
				m.resolve = func(context.Context, string, string) ([]netip.Addr, error) {
					return n.resolved, errors.New("synthetic lookup failure")
				}
			case "no answers":
				n.resolved = nil
			case "different address":
				n.resolved = parseLANAddresses("192.168.1.21")
			case "unbound address":
				n.set("192.168.1.20", "192.168.1.21")
				n.resolved = parseLANAddresses("192.168.1.21")
				listen := m.listen
				m.listen = func(network, addr string) (net.Listener, error) {
					if addr == "192.168.1.21:7878" {
						return nil, errors.New("synthetic bind failure")
					}
					return listen(network, addr)
				}
			}
			info, err := m.SetLAN(true)
			if err != nil || info.Error != "" || !slices.Equal(info.URLs, []string{"http://192.168.1.20:7878/"}) {
				t.Fatalf("omission: %+v, %v", info, err)
			}
		})
	}
}

func TestLANHostNameMatchesNormalizedAddress(t *testing.T) {
	for _, tc := range []struct{ served, resolved string }{
		{"192.168.1.20", "::ffff:192.168.1.20"},
		{"fd00::20", "fd00::20%test1"},
		{"fe80::20%test0", "fe80::20%test1"},
	} {
		t.Run(tc.served, func(t *testing.T) {
			m, n := testLANHostManager(t, nil)
			n.set(tc.served)
			n.hostName = "example-mac"
			n.resolved = parseLANAddresses("192.168.1.21", tc.resolved)
			info, err := m.SetLAN(true)
			if err != nil || len(info.URLs) == 0 || info.URLs[0] != "http://example-mac.local:7878/" {
				t.Fatalf("normalized name: %+v, %v", info, err)
			}
		})
	}
}
