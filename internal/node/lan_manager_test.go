package node

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

type lanTestNetwork struct {
	mu        sync.Mutex
	addresses []netip.Addr
	err       error
	hostName  string
	resolved  []netip.Addr
	fail      bool
	requested []string
}

func parseLANAddresses(addresses ...string) []netip.Addr {
	var result []netip.Addr
	for _, addr := range addresses {
		result = append(result, netip.MustParseAddr(addr))
	}
	return result
}

func (n *lanTestNetwork) source() ([]netip.Addr, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.addresses), n.err
}

func (n *lanTestNetwork) name(context.Context) (string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.hostName, nil
}

func (n *lanTestNetwork) resolve(context.Context, string, string) ([]netip.Addr, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.resolved), nil
}

func (n *lanTestNetwork) listen(network, addr string) (net.Listener, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.requested = append(n.requested, addr)
	if n.fail {
		return nil, errors.New("synthetic bind failure")
	}
	return net.Listen(network, "127.0.0.1:0")
}

func (n *lanTestNetwork) set(addresses ...string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.addresses = parseLANAddresses(addresses...)
}

type lanPublications struct {
	mu     sync.Mutex
	latest app.LANInfo
	count  int
	notify chan struct{}
}

func (p *lanPublications) publish(info app.LANInfo) {
	p.mu.Lock()
	p.latest, p.count = info, p.count+1
	p.mu.Unlock()
	select {
	case p.notify <- struct{}{}:
	default:
	}
}

func (p *lanPublications) snapshot() (app.LANInfo, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.latest, p.count
}

func testLANManager(t *testing.T, dir string, publish func(app.LANInfo)) (*lanManager, *lanTestNetwork) {
	t.Helper()
	n := &lanTestNetwork{addresses: parseLANAddresses("10.0.0.1")}
	ctx := context.WithValue(t.Context(), httpsContextKey{}, "node")
	m := newLANManager(ctx, dir, "7878", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Context().Value(httpsContextKey{}) != "node" {
			t.Error("missing Node base context")
		}
		_, _ = io.WriteString(w, "ui")
	}), slog.New(slog.NewTextHandler(io.Discard, nil)), publish)
	m.addresses, m.listen = n.source, n.listen
	m.debounce, m.pollInterval, m.fallbackInterval = time.Hour, time.Hour, time.Hour
	m.name, m.resolve = n.name, n.resolve
	t.Cleanup(m.Close)
	return m, n
}

func lanServers(m *lanManager) map[netip.Addr]*lanServer {
	m.mu.Lock()
	defer m.mu.Unlock()
	result := make(map[netip.Addr]*lanServer)
	for addr, s := range m.servers {
		result[addr] = s
	}
	return result
}

func requestLAN(t *testing.T, s *lanServer) {
	t.Helper()
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get("http://" + s.listener.Addr().String() + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil || string(body) != "ui" || resp.StatusCode != http.StatusOK {
		t.Fatalf("LAN response: %d %q, %v", resp.StatusCode, body, err)
	}
}

func TestLANManagerEnableOff(t *testing.T) {
	p := &lanPublications{}
	m, n := testLANManager(t, t.TempDir(), p.publish)
	n.set("192.168.1.2", "8.8.8.8", "127.0.0.1", "10.0.0.1", "fd00::1", "fe80::1%test0", "::", "ff02::1")
	info, err := m.SetLAN(true)
	want := []string{"http://10.0.0.1:7878/", "http://192.168.1.2:7878/", "http://[fd00::1]:7878/"}
	if err != nil || !info.Enabled || info.Fixed || info.Error != "" || !slices.Equal(info.URLs, want) {
		t.Fatalf("enable: %+v, %v", info, err)
	}
	if !slices.Equal(n.requested, []string{"10.0.0.1:7878", "192.168.1.2:7878", "[fd00::1]:7878", "[fe80::1%test0]:7878"}) {
		t.Fatalf("requested binds: %v", n.requested)
	}
	servers := lanServers(m)
	for _, s := range servers {
		requestLAN(t, s)
		if s.ReadHeaderTimeout != readHeaderTimeout {
			t.Fatalf("read header timeout = %v", s.ReadHeaderTimeout)
		}
	}
	info, err = m.SetLAN(false)
	if err != nil || !reflect.DeepEqual(info, app.LANInfo{}) {
		t.Fatalf("off: %+v, %v", info, err)
	}
	for _, s := range servers {
		assertHTTPSClosed(t, s.listener.Addr())
	}
	if published, count := p.snapshot(); !reflect.DeepEqual(published, info) || count != 2 {
		t.Fatalf("published %+v (%d)", published, count)
	}
	m.Close()
	if _, err := m.SetLAN(true); err == nil {
		t.Fatal("enabled LAN after Close")
	}
}

func TestLANManagerFailedEnablePreservesState(t *testing.T) {
	for _, on := range []bool{false, true} {
		for _, failure := range []string{"bind", "no addresses", "source"} {
			t.Run(failure+map[bool]string{false: " off", true: " on"}[on], func(t *testing.T) {
				m, n := testLANManager(t, t.TempDir(), nil)
				if on {
					if _, err := m.SetLAN(true); err != nil {
						t.Fatal(err)
					}
				}
				before := m.Info()
				n.set("192.168.1.2")
				switch failure {
				case "bind":
					n.fail = true
				case "no addresses":
					n.set("8.8.8.8", "127.0.0.1")
				case "source":
					n.err = errors.New("synthetic interface failure")
				}
				info, err := m.SetLAN(true)
				if err == nil || !reflect.DeepEqual(info, before) {
					t.Fatalf("failed enable: %+v, %v; before %+v", info, err, before)
				}
				for _, s := range lanServers(m) {
					requestLAN(t, s)
				}
				saved, err := loadLAN(m.dir)
				if on && (err != nil || !saved) {
					t.Fatalf("lost saved state: %v, %v", saved, err)
				}
				if !on && err == nil {
					t.Fatal("failed enable persisted")
				}
			})
		}
	}
}

func TestLANManagerPartialBind(t *testing.T) {
	m, n := testLANManager(t, t.TempDir(), nil)
	n.set("10.0.0.1", "192.168.1.2")
	m.listen = func(network, addr string) (net.Listener, error) {
		if addr == "10.0.0.1:7878" {
			return nil, errors.New("synthetic bind failure")
		}
		return n.listen(network, addr)
	}
	info, err := m.SetLAN(true)
	if err != nil || !info.Enabled || !slices.Equal(info.URLs, []string{"http://192.168.1.2:7878/"}) {
		t.Fatalf("partial bind: %+v, %v", info, err)
	}
	for _, s := range lanServers(m) {
		requestLAN(t, s)
	}
}

func TestLANManagerConcurrentSets(t *testing.T) {
	p := &lanPublications{}
	m, _ := testLANManager(t, t.TempDir(), p.publish)
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			if _, err := m.SetLAN(i%3 != 0); err != nil {
				t.Error(err)
			}
			_ = m.Info()
		})
	}
	wg.Wait()
	info, err := m.SetLAN(true)
	if err != nil {
		t.Fatal(err)
	}
	if published, _ := p.snapshot(); !reflect.DeepEqual(published, info) {
		t.Fatalf("stale publication: %+v, current %+v", published, info)
	}
	if saved, err := loadLAN(m.dir); err != nil || !saved {
		t.Fatalf("saved final state: %v, %v", saved, err)
	}
}

func TestRenameWhileLANChanges(t *testing.T) {
	for _, change := range []string{"disable", "remove address"} {
		t.Run(change, func(t *testing.T) {
			p := testEndpointPublisher(t)
			pub := &lanPublications{}
			lan, n := testLANManager(t, p.dir, func(info app.LANInfo) {
				pub.publish(info)
				p.setLAN(info)
			})
			if _, err := lan.SetLAN(true); err != nil {
				t.Fatal(err)
			}
			read := p.id
			lan.publishMu.Lock()
			renamed := make(chan error, 1)
			go func() { renamed <- p.renameAndAdvertise("Builder", lan) }()
			// Delay publication until both the new name and the updated LAN
			// state are visible. Neither publisher may use an earlier snapshot.
			waitFor := func(ready func() bool) {
				deadline := time.Now().Add(10 * time.Second)
				for !ready() {
					if time.Now().After(deadline) {
						lan.publishMu.Unlock()
						t.Fatal("state did not change before publication")
					}
					time.Sleep(time.Millisecond)
				}
			}
			waitFor(func() bool { return read.publishedName() == "Builder" })
			updated := make(chan error, 1)
			go func() {
				if change == "disable" {
					_, err := lan.SetLAN(false)
					updated <- err
					return
				}
				n.set()
				lan.rescan()
				updated <- nil
			}()
			waitFor(func() bool { return len(lan.Info().URLs) == 0 })
			lan.publishMu.Unlock()
			if err := <-renamed; err != nil {
				t.Fatal(err)
			}
			if err := <-updated; err != nil {
				t.Fatal(err)
			}
			info, count := pub.snapshot()
			if count != 3 || len(info.URLs) != 0 || info.Enabled != (change != "disable") {
				t.Fatalf("stale LAN publication after %s: %+v (%d)", change, info, count)
			}
			if err := p.flush(); err != nil {
				t.Fatal(err)
			}
			if got := p.id.Roster.Owners()[0]; got.Name != "Builder" || len(got.Endpoints) != 0 {
				t.Fatalf("stale roster: %+v", got)
			}
		})
	}
}
