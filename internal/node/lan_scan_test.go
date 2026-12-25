package node

import (
	"errors"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

func (p *lanPublications) wait(t *testing.T, want func(app.LANInfo) bool) app.LANInfo {
	t.Helper()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		info, _ := p.snapshot()
		if want(info) {
			return info
		}
		select {
		case <-p.notify:
		case <-timer.C:
			t.Fatalf("LAN publication did not arrive: %+v", info)
		}
	}
}

func TestLANRescanAddsRemovesAndPublishes(t *testing.T) {
	p := &lanPublications{notify: make(chan struct{}, 1)}
	m, n := testLANManager(t, t.TempDir(), p.publish)
	m.pollInterval, m.fallbackInterval = 5*time.Millisecond, 5*time.Millisecond
	if _, err := m.SetLAN(true); err != nil {
		t.Fatal(err)
	}
	old := lanServers(m)[netip.MustParseAddr("10.0.0.1")]
	n.set("10.0.0.1", "192.168.1.2")
	p.wait(t, func(info app.LANInfo) bool { return len(info.URLs) == 2 })
	servers := lanServers(m)
	if servers[netip.MustParseAddr("10.0.0.1")] != old {
		t.Fatal("rescan rebound an unchanged address")
	}
	for _, s := range servers {
		requestLAN(t, s)
	}
	n.set("192.168.1.2")
	p.wait(t, func(info app.LANInfo) bool {
		return slices.Equal(info.URLs, []string{"http://192.168.1.2:7878/"})
	})
	assertHTTPSClosed(t, old.listener.Addr())
	_, count := p.snapshot()
	m.rescan()
	if _, after := p.snapshot(); after != count {
		t.Fatalf("unchanged rescan republished: %d -> %d", count, after)
	}
	n.set()
	p.wait(t, func(info app.LANInfo) bool { return info.Enabled && len(info.URLs) == 0 && info.Error != "" })
	n.set("10.0.0.2")
	p.wait(t, func(info app.LANInfo) bool {
		return info.Error == "" && slices.Equal(info.URLs, []string{"http://10.0.0.2:7878/"})
	})
	if saved, err := loadLAN(m.dir); err != nil || !saved {
		t.Fatalf("rescan changed saved intent: %v, %v", saved, err)
	}
	servers = lanServers(m)
	m.Close()
	for _, s := range servers {
		assertHTTPSClosed(t, s.listener.Addr())
	}
	select {
	case <-m.done:
	default:
		t.Fatal("Close left rescans running")
	}
}

func TestLANRescanSourceFailure(t *testing.T) {
	p := &lanPublications{}
	m, n := testLANManager(t, t.TempDir(), p.publish)
	if _, err := m.SetLAN(true); err != nil {
		t.Fatal(err)
	}
	n.err = errors.New("synthetic interface failure")
	m.rescan()
	info, count := p.snapshot()
	if !info.Enabled || len(info.URLs) != 1 || !strings.Contains(info.Error, "interface failure") || count != 2 {
		t.Fatalf("rescan failure: %+v (%d)", info, count)
	}
	for _, s := range lanServers(m) {
		requestLAN(t, s)
	}
	m.rescan()
	if _, count := p.snapshot(); count != 2 {
		t.Fatalf("unchanged failure republished: %d", count)
	}
	n.err = nil
	m.rescan()
	if info, count := p.snapshot(); info.Error != "" || count != 3 {
		t.Fatalf("rescan recovery: %+v (%d)", info, count)
	}
}

func TestLANServeFailure(t *testing.T) {
	p := &lanPublications{}
	m, _ := testLANManager(t, t.TempDir(), p.publish)
	if _, err := m.SetLAN(true); err != nil {
		t.Fatal(err)
	}
	s := lanServers(m)[netip.MustParseAddr("10.0.0.1")]
	requestLAN(t, s)
	if err := s.listener.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.done:
	case <-time.After(5 * time.Second):
		t.Fatal("serve failure did not finish")
	}
	if info, count := p.snapshot(); !info.Enabled || len(info.URLs) != 0 || !strings.Contains(info.Error, "serve LAN") || count != 2 {
		t.Fatalf("serve failure: %+v (%d)", info, count)
	}
	m.rescan()
	if info, count := p.snapshot(); len(info.URLs) != 1 || info.Error != "" || count != 3 {
		t.Fatalf("serve recovery: %+v (%d)", info, count)
	}
}
