package node

import (
	"context"
	"net/netip"
	"slices"
	"testing"
	"time"
)

func TestLANHostNameOrderingAndDisable(t *testing.T) {
	m, n := testLANHostManager(t, nil)
	n.set("192.168.1.20", "10.0.0.2", "fd00::20")
	n.hostName = "example-mac"
	n.resolved = parseLANAddresses("192.168.1.20")
	info, err := m.SetLAN(true)
	want := []string{"http://example-mac.local:7878/", "http://10.0.0.2:7878/", "http://192.168.1.20:7878/", "http://[fd00::20]:7878/"}
	if err != nil || !slices.Equal(info.URLs, want) {
		t.Fatalf("ordered URLs: %v, %v", info.URLs, err)
	}
	info, err = m.SetLAN(false)
	if err != nil || info.Enabled || len(info.URLs) != 0 || m.hostName != "" {
		t.Fatalf("disabled: %+v, %v", info, err)
	}
}

func TestLANHostNameStart(t *testing.T) {
	m, n := testLANHostManager(t, nil)
	n.hostName = "example-mac"
	n.resolved = parseLANAddresses("10.0.0.1")
	if err := m.start(true); err != nil {
		t.Fatal(err)
	}
	if info := m.Info(); !slices.Equal(info.URLs, []string{"http://example-mac.local:7878/", "http://10.0.0.1:7878/"}) {
		t.Fatalf("startup URLs: %v", info.URLs)
	}
}

func TestLANHostNameServeFailure(t *testing.T) {
	p := &lanPublications{}
	m, n := testLANHostManager(t, p.publish)
	n.hostName = "example-mac"
	n.resolved = parseLANAddresses("10.0.0.1")
	if _, err := m.SetLAN(true); err != nil {
		t.Fatal(err)
	}
	s := lanServers(m)[netip.MustParseAddr("10.0.0.1")]
	if err := s.listener.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.done:
	case <-time.After(5 * time.Second):
		t.Fatal("serve failure did not finish")
	}
	if info, count := p.snapshot(); len(info.URLs) != 0 || info.Error == "" || count != 2 {
		t.Fatalf("serve failure: %+v (%d)", info, count)
	}
}

func TestLANHostNameURLLimit(t *testing.T) {
	m, n := testLANHostManager(t, nil)
	n.addresses = nil
	for i := range 65 {
		n.addresses = append(n.addresses, netip.AddrFrom4([4]byte{10, 0, 0, byte(i)}))
	}
	n.hostName = "example-mac"
	n.resolved = n.addresses[:1]
	info, err := m.SetLAN(true)
	if err != nil || len(info.URLs) != 64 || info.URLs[0] != "http://example-mac.local:7878/" {
		t.Fatalf("URL limit: %+v, %v", info, err)
	}
	if !slices.IsSorted(info.URLs[1:]) {
		t.Fatalf("IP URLs are not sorted: %v", info.URLs)
	}
	for _, url := range info.URLs {
		if len(url) > 256 {
			t.Fatalf("oversized URL: %q", url)
		}
	}
}

func TestLANHostNameRescanPublishesRename(t *testing.T) {
	p := &lanPublications{}
	m, n := testLANHostManager(t, p.publish)
	n.hostName = "example-mac"
	n.resolved = parseLANAddresses("10.0.0.1")
	if _, err := m.SetLAN(true); err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"renamed-mac", "", "example-mac"} {
		n.mu.Lock()
		n.hostName = name
		n.mu.Unlock()
		m.rescan()
		info, count := p.snapshot()
		want := []string{"http://10.0.0.1:7878/"}
		if name != "" {
			want = append([]string{"http://" + name + ".local:7878/"}, want...)
		}
		if count != i+2 || !slices.Equal(info.URLs, want) {
			t.Fatalf("rename publication: %+v (%d), want %v", info, count, want)
		}
		m.rescan()
		if _, after := p.snapshot(); after != count {
			t.Fatalf("unchanged name republished: %d -> %d", count, after)
		}
	}
}

func TestLANHostNameResolutionOutsideInfoAndLock(t *testing.T) {
	m, n := testLANHostManager(t, nil)
	n.hostName = "example-mac"
	n.resolved = parseLANAddresses("10.0.0.1")
	nameCalls, lookupCalls := 0, 0
	assertUnlocked := func() {
		t.Helper()
		if !m.mu.TryLock() {
			t.Fatal("host name discovery holds the manager lock")
		}
		m.mu.Unlock()
		if len(lanServers(m)) != 1 {
			t.Fatal("host name discovery ran before listeners were known")
		}
	}
	m.name = func(ctx context.Context) (string, error) {
		assertUnlocked()
		nameCalls++
		return n.name(ctx)
	}
	m.resolve = func(ctx context.Context, network, host string) ([]netip.Addr, error) {
		assertUnlocked()
		lookupCalls++
		return n.resolve(ctx, network, host)
	}
	if _, err := m.SetLAN(true); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		_ = m.Info()
	}
	if nameCalls != 1 || lookupCalls != 1 {
		t.Fatalf("Info repeated discovery: %d name calls, %d lookups", nameCalls, lookupCalls)
	}
}

func TestLANHostNameLookupTimeout(t *testing.T) {
	m, n := testLANHostManager(t, nil)
	n.hostName = "example-mac"
	m.resolve = func(ctx context.Context, _, _ string) ([]netip.Addr, error) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(5 * time.Second):
			t.Error("lookup was not canceled")
			return nil, nil
		}
	}
	info, err := m.SetLAN(true)
	if err != nil || !slices.Equal(info.URLs, []string{"http://10.0.0.1:7878/"}) {
		t.Fatalf("lookup timeout: %+v, %v", info, err)
	}
}
