package node

import (
	"net/netip"
	"net/url"
	"strings"

	"github.com/openvandra/keywire/go/nodekit"
	"github.com/openvandra/vandra/internal/app"
)

func nodeEndpoints(user []string, https app.HTTPSInfo, lan app.LANInfo) []string {
	var out []string
	add := func(endpoint string) {
		normalized, err := NormalizeEndpoint(endpoint)
		if err == nil {
			out = append(out, normalized)
		}
	}
	for _, endpoint := range user {
		add(endpoint)
	}
	add(https.URL)
	var names, ipv4, ipv6 []string
	for _, endpoint := range lan.URLs {
		u, err := url.Parse(endpoint)
		if err != nil {
			continue
		}
		host := u.Hostname()
		addr, err := netip.ParseAddr(host)
		switch {
		case err != nil:
			if strings.HasSuffix(host, ".local") {
				names = append(names, endpoint)
			}
		case addr.Zone() != "":
			continue
		case addr.Is4():
			ipv4 = append(ipv4, endpoint)
		default:
			ipv6 = append(ipv6, endpoint)
		}
	}
	for _, group := range [][]string{names, ipv4, ipv6} {
		for _, endpoint := range group {
			add(endpoint)
		}
	}
	// NormalizeEndpoint has already validated every entry against keywire.
	merged, _ := nodekit.MergeEndpoints(out)
	return merged
}
