package node

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/openvandra/keywire/go/nodekit/lan"
	"github.com/openvandra/vandra/internal/app"
)

type lanManager struct {
	ctx              context.Context
	dir, port        string
	handler          http.Handler
	log              *slog.Logger
	publish          func(app.LANInfo)
	addresses        func() ([]netip.Addr, error)
	name             func(context.Context) (string, error)
	resolve          func(context.Context, string, string) ([]netip.Addr, error)
	listen           func(string, string) (net.Listener, error)
	networkChanged   func()
	debounce         time.Duration
	pollInterval     time.Duration
	fallbackInterval time.Duration
	opMu             sync.Mutex
	publishMu        sync.Mutex
	mu               sync.Mutex
	enabled          bool
	fixed            bool
	byDefault        bool // served before the owner chooses
	// waitForAddress starts a fixed LAN with no address to serve, as a
	// Node's Exit does offline, rather than failing; serving follows.
	waitForAddress bool
	// api is whether the API answers plain HTTP from the local network;
	// apiFixed, that it was set at startup.
	api      atomic.Bool
	apiFixed bool

	closed     bool
	servers    map[netip.Addr]*lanServer
	serveError string
	hostName   string
	stop       context.CancelFunc
	done       chan struct{}
}

var _ app.LAN = (*lanManager)(nil)

func newLANManager(ctx context.Context, dir, port string, handler http.Handler, log *slog.Logger, publish func(app.LANInfo)) *lanManager {
	return &lanManager{ctx: ctx, dir: dir, port: port, handler: handler, log: log, publish: publish,
		addresses: lan.Addresses, name: lanHostName, resolve: net.DefaultResolver.LookupNetIP, listen: net.Listen,
		servers: make(map[netip.Addr]*lanServer)}
}

func (m *lanManager) SetLAN(enabled bool) (app.LANInfo, error) {
	m.opMu.Lock()
	m.mu.Lock()
	fixed, closed := m.fixed, m.closed
	m.mu.Unlock()
	var err error
	switch {
	case fixed:
		err = fmt.Errorf("change LAN: %w", app.ErrLANFixed)
	case closed:
		err = errors.New("LAN manager is closed")
	default:
		if enabled {
			_, err = m.reconcile(true)
		} else {
			m.disable()
		}
		if err == nil {
			if saveErr := saveLAN(m.dir, enabled); saveErr != nil {
				err = fmt.Errorf("persist LAN setting: %w", saveErr)
				m.mu.Lock()
				m.serveError = err.Error()
				m.mu.Unlock()
			}
		}
		m.mu.Lock()
		on := m.enabled
		m.mu.Unlock()
		m.follow(on)
	}
	info := m.Info()
	m.opMu.Unlock()
	m.changed()
	return info, err
}

func (m *lanManager) SetLANAPI(enabled bool) (app.LANInfo, error) {
	m.opMu.Lock()
	var err error
	if m.apiFixed {
		err = app.ErrLANAPIFixed
	} else if err = saveLANAPI(m.dir, enabled, m.byDefault); err != nil {
		err = fmt.Errorf("persist LAN API setting: %w", err)
	} else {
		m.api.Store(enabled)
	}
	info := m.Info()
	m.opMu.Unlock()
	m.changed()
	return info, err
}

func (m *lanManager) LANAPI() bool { return m.api.Load() }

func (m *lanManager) disable() {
	m.mu.Lock()
	old := m.servers
	m.servers = make(map[netip.Addr]*lanServer)
	m.enabled, m.serveError = false, ""
	m.hostName = ""
	m.mu.Unlock()
	stopLANServers(old)
}

func (m *lanManager) Info() app.LANInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	info := app.LANInfo{Enabled: m.enabled, Fixed: m.fixed, Error: m.serveError, API: m.api.Load(), APIFixed: m.apiFixed}
	addrs := make([]netip.Addr, 0, len(m.servers))
	for addr := range m.servers {
		addrs = append(addrs, addr)
	}
	port, _ := strconv.ParseUint(m.port, 10, 16)
	endpoints, _ := lan.Endpoints("ws", "", addrs, uint16(port), "/ws")
	for _, endpoint := range endpoints {
		info.URLs = append(info.URLs, "http"+strings.TrimSuffix(strings.TrimPrefix(endpoint, "ws"), "/ws")+"/")
	}
	slices.Sort(info.URLs)
	if m.hostName != "" {
		named, _ := lan.Endpoints("ws", m.hostName, nil, uint16(port), "/ws")
		info.URLs = append([]string{"http" + strings.TrimSuffix(strings.TrimPrefix(named[0], "ws"), "/ws") + "/"}, info.URLs...)
	}
	return info
}

func (m *lanManager) changed() {
	// Snapshot inside the publication lock so an older setting cannot arrive last.
	m.publishMu.Lock()
	defer m.publishMu.Unlock()
	if m.publish != nil {
		m.publish(m.Info())
	}
}

func (m *lanManager) Close() {
	m.opMu.Lock()
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	if m.stop != nil {
		m.stop()
		m.stop = nil
	}
	m.disable()
	done := m.done
	m.opMu.Unlock()
	if done != nil {
		<-done
	}
}
