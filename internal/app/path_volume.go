package app

import (
	"context"
	"net"
	"net/netip"
	"os"
	"strings"
	"time"
)

// splitShare is the host and share of a UNC path.
func splitShare(p string) (host, share string, ok bool) {
	rest, ok := strings.CutPrefix(p, `\\`)
	if !ok {
		return "", "", false
	}
	host, rest, _ = strings.Cut(rest, `\`)
	share, _, _ = strings.Cut(rest, `\`)
	return host, share, host != "" && share != ""
}

// administrativeShare says whether a share is a whole drive's or the
// system's own.
func administrativeShare(share string) bool {
	return len(share) == 2 && share[1] == '$' && isDriveLetter(share[0]) || strings.EqualFold(share, "ADMIN$")
}

func bareHost(host string) string { return strings.ToLower(strings.TrimRight(host, ".")) }

// hostAddress is the address a UNC host spells, IPv6 as Windows has it.
func hostAddress(host string) (netip.Addr, bool) {
	if v6, ok := strings.CutSuffix(host, ".ipv6-literal.net"); ok {
		host = strings.ReplaceAll(strings.Replace(v6, "s", "%", 1), "-", ":")
	}
	addr, err := netip.ParseAddr(host)
	return addr.WithZone("").Unmap(), err == nil
}

// loopbackHost says whether a UNC host is this machine by its spelling, or
// a system on it with this machine's drives mounted.
func loopbackHost(host string) bool {
	name := bareHost(host)
	if addr, ok := hostAddress(name); ok {
		return addr.IsLoopback() || addr.IsUnspecified()
	}
	return name == "" || name == "wsl$" || name == "localhost" || strings.HasSuffix(name, ".localhost")
}

const hostLookupWait = 3 * time.Second

// What this machine is called and where it is; tests stand in for them.
var (
	hostNames = func() []string {
		name, err := os.Hostname()
		if err != nil {
			return nil
		}
		short, _, _ := strings.Cut(name, ".")
		// NetBIOS keeps 15 characters.
		return []string{name, short, short[:min(len(short), 15)]}
	}
	hostAddresses = func() ([]netip.Addr, error) {
		nets, err := net.InterfaceAddrs()
		var addrs []netip.Addr
		for _, n := range nets {
			if p, err := netip.ParsePrefix(n.String()); err == nil {
				addrs = append(addrs, p.Addr().Unmap())
			}
		}
		return addrs, err
	}
	lookupHost = func(ctx context.Context, name string) ([]netip.Addr, error) {
		ctx, cancel := context.WithTimeout(ctx, hostLookupWait)
		defer cancel()
		return net.DefaultResolver.LookupNetIP(ctx, "ip", name)
	}
)

// ownShare says whether the UNC path p is on this machine, by any name of
// it, or on a host that cannot be told from it.
func (g *pathFilter) ownShare(p string) bool {
	host, _, ok := splitShare(p)
	if !ok {
		return false
	}
	name := bareHost(host)
	own, known := g.hosts[name]
	if !known {
		own = ownHost(g.ctx, name)
		if g.hosts == nil {
			g.hosts = make(map[string]bool)
		}
		g.hosts[name] = own
	}
	return own
}

func ownHost(ctx context.Context, name string) bool {
	// WebDAV hosts carry a port after an "@"; they are not looked up.
	if loopbackHost(name) || strings.ContainsRune(name, '@') {
		return true
	}
	for _, own := range hostNames() {
		if strings.EqualFold(own, name) {
			return true
		}
	}
	own, err := hostAddresses()
	if err != nil {
		return true
	}
	addrs := []netip.Addr{}
	if addr, ok := hostAddress(name); ok {
		addrs = append(addrs, addr)
	} else if addrs, err = lookupHost(ctx, name); err != nil || len(addrs) == 0 {
		return true
	}
	for _, addr := range addrs {
		addr = addr.WithZone("").Unmap()
		if addr.IsLoopback() || addr.IsUnspecified() {
			return true
		}
		for _, mine := range own {
			if mine.WithZone("") == addr {
				return true
			}
		}
	}
	return false
}

// networkDevice says whether an NT device path is a network redirector's.
func networkDevice(p string) bool {
	device, _, _ := strings.Cut(strings.TrimPrefix(strings.ToLower(p), `\device\`), `\`)
	return device == "mup" || strings.Contains(device, "redirector") || strings.Contains(device, "rdr")
}

// windowsLongPath is p in the form Windows takes past its usual limit, as
// the os package gives it, when it is long enough to need it.
func windowsLongPath(p string) string {
	if len(p) < 248 || strings.HasPrefix(p, `\\?\`) {
		return p
	}
	clean, err := cleanWindowsAbsolutePath(p)
	if err != nil {
		return p
	}
	if rest, ok := strings.CutPrefix(clean, `\\`); ok {
		return `\\?\UNC\` + rest
	}
	return `\\?\` + clean
}
