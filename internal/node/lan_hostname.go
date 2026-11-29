package node

import (
	"context"
	"net/netip"
	"strings"
	"time"
)

func validLANHostName(name string) string {
	if len(name) == 0 || len(name) > 63 || name[0] == '-' || name[len(name)-1] == '-' {
		return ""
	}
	for _, c := range name {
		switch {
		case c == '-', c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		default:
			return ""
		}
	}
	return strings.ToLower(name)
}

func (m *lanManager) resolveHostName() (string, []netip.Addr) {
	name, err := m.name(m.ctx)
	if err != nil {
		return "", nil
	}
	name = validLANHostName(name)
	if name == "" {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(m.ctx, 500*time.Millisecond)
	defer cancel()
	addresses, err := m.resolve(ctx, "ip", name+".local")
	if err != nil {
		return "", nil
	}
	return name, addresses
}

func matchesLANServers(addresses []netip.Addr, servers map[netip.Addr]*lanServer) bool {
	for _, address := range addresses {
		for served := range servers {
			if address.Unmap().WithZone("") == served.Unmap().WithZone("") {
				return true
			}
		}
	}
	return false
}
