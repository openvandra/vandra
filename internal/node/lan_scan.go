package node

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"

	"github.com/openvandra/keywire/go/nodekit/lan"
)

var errNoLANAddresses = errors.New("no eligible LAN addresses")

// maxLANAddresses leaves one endpoint slot for the machine host name.
const maxLANAddresses = lan.MaxEndpointAddrs - 1

// reconcile is serialized by opMu; mu protects listeners while binding their replacements.
func (m *lanManager) reconcile(requireListener bool) (bool, error) {
	addresses, err := m.eligible()
	if err != nil {
		return false, err
	}
	if len(addresses) > maxLANAddresses {
		m.log.Warn("too many LAN addresses; serving the first ones", "served", maxLANAddresses, "dropped", addresses[maxLANAddresses:])
		addresses = addresses[:maxLANAddresses]
	}
	m.mu.Lock()
	next := make(map[netip.Addr]*lanServer)
	added := make(map[netip.Addr]*lanServer)
	for _, addr := range addresses {
		if s := m.servers[addr]; s != nil {
			next[addr] = s
			continue
		}
		s, err := m.listenAt(addr)
		if err != nil {
			m.log.Warn("listen LAN failed", "address", addr, "err", err)
			continue
		}
		next[addr], added[addr] = s, s
	}
	if len(next) == 0 {
		err = errors.New("no LAN address could be bound")
		if len(addresses) == 0 {
			err = errNoLANAddresses
		}
		if requireListener {
			m.mu.Unlock()
			return false, err
		}
	}
	removed := make(map[netip.Addr]*lanServer)
	for addr, s := range m.servers {
		if next[addr] != s {
			removed[addr] = s
		}
	}
	message := ""
	if err != nil {
		message = err.Error()
	}
	changed := len(added) != 0 || len(removed) != 0 || message != m.serveError || !m.enabled
	hasServers := len(next) != 0
	m.servers, m.enabled, m.serveError = next, true, message
	m.mu.Unlock()
	for addr, s := range added {
		m.serve(addr, s)
	}
	stopLANServers(removed)
	var name string
	var resolved []netip.Addr
	if hasServers {
		name, resolved = m.resolveHostName()
	}
	m.mu.Lock()
	if !matchesLANServers(resolved, m.servers) {
		name = ""
	}
	changed = changed || m.hostName != name
	m.hostName = name
	m.mu.Unlock()
	return changed, err
}

func (m *lanManager) rescan() {
	m.opMu.Lock()
	m.mu.Lock()
	enabled := m.enabled && !m.closed
	m.mu.Unlock()
	changed := false
	if enabled {
		var err error
		changed, err = m.reconcile(false)
		if err != nil {
			m.mu.Lock()
			changed = changed || m.serveError != err.Error()
			m.serveError = err.Error()
			m.mu.Unlock()
			if changed {
				m.log.Error("rescan LAN failed", "err", err)
			}
		}
	}
	m.opMu.Unlock()
	if changed {
		m.changed()
	}
}

// eligible lists this machine's local network addresses, sorted.
func (m *lanManager) eligible() ([]netip.Addr, error) {
	addresses, err := m.addresses()
	if err != nil {
		return nil, fmt.Errorf("list LAN addresses: %w", err)
	}
	addresses = slices.DeleteFunc(addresses, func(addr netip.Addr) bool { return !lan.Local(addr) })
	for i := range addresses {
		addresses[i] = addresses[i].Unmap()
	}
	slices.SortFunc(addresses, netip.Addr.Compare)
	return slices.Compact(addresses), nil
}
