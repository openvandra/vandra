package node

import (
	"log/slog"
	"net/netip"
	"net/url"
	"slices"
	"strconv"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/nodekit/lan"
	"github.com/openvandra/vandra/internal/app"
)

const lanService = "_vandra._tcp"

var lanGroup = netip.MustParseAddr("239.255.78.78")

// advertiser maps the web listeners onto the Node's discovery advertisement.
type advertiser struct {
	name        func() string
	networkName func() string
	network     keywire.NetworkID
	key         keywire.Key
	log         *slog.Logger
	advert      lan.Advertiser
}

func (a *advertiser) update(info app.LANInfo) {
	served := servedAddrs(info)
	if len(served) == 0 {
		a.advert.Stop()
		return
	}
	addrs := make([]netip.Addr, 0, min(len(served), lan.MaxAddrs))
	for _, addr := range served[:min(len(served), lan.MaxAddrs)] {
		addrs = append(addrs, addr.Addr())
	}
	err := a.advert.Set(lan.Advert{
		Service: lanService, Network: a.network, Key: a.key,
		Name: a.name(), NetworkName: a.networkName(),
		Port: served[0].Port(), Path: "/ws", Addrs: addrs,
		Datagrams: &lan.Datagrams{Group: lanGroup, Port: served[0].Port()},
	})
	if err != nil {
		a.log.Warn("advertising on the local network failed", "err", err)
	}
}

func (a *advertiser) close() { a.advert.Close() }

// servedAddrs are the IPv4 addresses among info's URLs, which all share
// one port; names and IPv6 are left to the addresses beside them.
func servedAddrs(info app.LANInfo) []netip.AddrPort {
	if !info.Enabled {
		return nil
	}
	var served []netip.AddrPort
	for _, link := range info.URLs {
		u, err := url.Parse(link)
		if err != nil {
			continue
		}
		addr, err := netip.ParseAddr(u.Hostname())
		port, perr := strconv.ParseUint(u.Port(), 10, 16)
		if err != nil || perr != nil || !addr.Is4() {
			continue
		}
		served = append(served, netip.AddrPortFrom(addr, uint16(port)))
	}
	slices.SortFunc(served, func(a, b netip.AddrPort) int { return a.Compare(b) })
	return slices.Compact(served)
}
