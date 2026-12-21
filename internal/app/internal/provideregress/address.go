package provideregress

import (
	"context"
	"net"
	"net/netip"
	"strings"
)

type addressClass int

const (
	public addressClass = iota
	private
	forbidden
)

func prefixes(list string) []netip.Prefix {
	var result []netip.Prefix
	for _, cidr := range strings.Fields(list) {
		result = append(result, netip.MustParsePrefix(cidr))
	}
	return result
}

var blocked = prefixes(`0.0.0.0/8 169.254.0.0/16 192.0.0.0/24 192.0.2.0/24 192.88.99.0/24
198.18.0.0/15 198.51.100.0/24 203.0.113.0/24 224.0.0.0/4 240.0.0.0/4
::/128 fe80::/10 fec0::/10 ff00::/8 100::/64 2001:db8::/32`)

var (
	shared           = netip.MustParsePrefix("100.64.0.0/10")
	nat64            = netip.MustParsePrefix("64:ff9b::/96")
	localTranslation = netip.MustParsePrefix("64:ff9b:1::/48")
	sixToFour        = netip.MustParsePrefix("2002::/16")
	teredo           = netip.MustParsePrefix("2001::/32")
)

func classify(ip netip.Addr) addressClass {
	if !ip.IsValid() || ip.Zone() != "" {
		return forbidden
	}
	ip = ip.Unmap()
	for _, prefix := range blocked {
		if prefix.Contains(ip) {
			return forbidden
		}
	}
	if ip.IsPrivate() || ip.IsLoopback() || shared.Contains(ip) {
		return private
	}
	if ip.Is4() {
		return public
	}
	octets := ip.As16()
	switch {
	case nat64.Contains(ip):
		return classify(netip.AddrFrom4([4]byte(octets[12:])))
	case localTranslation.Contains(ip):
		if octets[8] != 0 {
			return forbidden
		}
		return classify(netip.AddrFrom4([4]byte{octets[6], octets[7], octets[9], octets[10]}))
	case sixToFour.Contains(ip):
		return classify(netip.AddrFrom4([4]byte(octets[2:6])))
	case teredo.Contains(ip):
		server := netip.AddrFrom4([4]byte(octets[4:8]))
		client := netip.AddrFrom4([4]byte{^octets[12], ^octets[13], ^octets[14], ^octets[15]})
		return max(classify(server), classify(client))
	}
	return public
}

func (dest Destination) Check(ctx context.Context, allowPrivate bool) error {
	_, err := dest.resolve(ctx, net.DefaultResolver.LookupNetIP, allowPrivate)
	return err
}

func (dest Destination) resolve(ctx context.Context, lookup func(context.Context, string, string) ([]netip.Addr, error), allowPrivate bool) (netip.Addr, error) {
	if err := ctx.Err(); err != nil {
		return netip.Addr{}, err
	}
	host := dest.base.Hostname()
	var addresses []netip.Addr
	switch {
	case host == "":
		return netip.Addr{}, ErrDestination
	case host == "localhost":
		addresses = []netip.Addr{netip.MustParseAddr("127.0.0.1"), netip.IPv6Loopback()}
	default:
		if literal, err := netip.ParseAddr(host); err == nil {
			addresses = []netip.Addr{literal}
		} else {
			resolved, err := lookup(ctx, "ip", host)
			if err != nil || len(resolved) == 0 || len(resolved) > 256 {
				return netip.Addr{}, ErrDestination
			}
			addresses = resolved
		}
	}
	for _, ip := range addresses {
		class := classify(ip)
		if class == forbidden || class == private && !(dest.local && allowPrivate) {
			return netip.Addr{}, ErrDestination
		}
		if dest.base.Scheme == "http" && (class != private || dest.loopback && !ip.IsLoopback()) {
			return netip.Addr{}, ErrDestination
		}
	}
	return addresses[0], nil
}
