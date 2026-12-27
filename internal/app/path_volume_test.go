package app

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"
)

func TestPathGuardOwnShare(t *testing.T) {
	names, addresses, lookup := hostNames, hostAddresses, lookupHost
	t.Cleanup(func() { hostNames, hostAddresses, lookupHost = names, addresses, lookup })
	lookups := 0
	hostNames = func() []string { return []string{"station.example.test", "station"} }
	hostAddresses = func() ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("192.0.2.4"), netip.MustParseAddr("2001:db8::4")}, nil
	}
	var asked context.Context
	lookupHost = func(ctx context.Context, name string) ([]netip.Addr, error) {
		asked = ctx
		lookups++
		addr, ok := map[string]string{
			"alias": "192.0.2.4", "alias6": "2001:db8::4", "loop": "127.0.0.1", "server": "192.0.2.7",
		}[name]
		if !ok {
			return nil, errors.New("no such host")
		}
		return []netip.Addr{netip.MustParseAddr(addr)}, nil
	}
	for host, want := range map[string]bool{
		"STATION": true, "station.example.test.": true, "192.0.2.4": true, "2001-db8--4.ipv6-literal.net": true,
		"127.0.0.2": true, "localhost": true, "alias": true, "alias6": true, "loop": true, "unknown": true,
		"server@80": true, "server": false, "SERVER.": false, "192.0.2.7": false, "2001-db8--7.ipv6-literal.net": false,
	} {
		if got := (&pathFilter{}).ownShare(`\\` + host + `\share\work`); got != want {
			t.Errorf("own share on %q: %v, want %v", host, got, want)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	g := &pathFilter{ctx: ctx}
	lookups = 0
	for range 3 {
		g.ownShare(`\\server\share\work`)
	}
	if lookups != 1 {
		t.Errorf("looked a host up %d times in one request", lookups)
	}
	if asked == nil || asked.Err() == nil {
		t.Error("the lookup does not end with the request")
	}
	if g.ownShare(`C:\work`) {
		t.Error("a drive was taken for a share")
	}
	hostAddresses = func() ([]netip.Addr, error) { return nil, errors.New("not told") }
	if !(&pathFilter{}).ownShare(`\\server\share`) {
		t.Error("accepted a share without knowing this machine's addresses")
	}
}

func TestPathGuardWindowsLongPath(t *testing.T) {
	long := strings.Repeat("d", 250)
	for p, want := range map[string]string{
		`C:\work`:                `C:\work`,
		`C:\` + long:             `\\?\C:\` + long,
		`C:/` + long + `/a`:      `\\?\C:\` + long + `\a`,
		`\\server\share\` + long: `\\?\UNC\server\share\` + long,
		`\\?\C:\` + long:         `\\?\C:\` + long,
	} {
		if got := windowsLongPath(p); got != want {
			t.Errorf("long form of %q: %q, want %q", p, got, want)
		}
	}
}

func TestPathGuardNetworkDevice(t *testing.T) {
	for p, want := range map[string]bool{
		`\Device\Mup\server\share`: true, `\Device\LanmanRedirector\;Z:0\server\share`: true,
		`\Device\HarddiskVolume3\work`: false, `\Device\ImDisk0\work`: false,
	} {
		if got := networkDevice(p); got != want {
			t.Errorf("network device %q: %v", p, got)
		}
	}
}
