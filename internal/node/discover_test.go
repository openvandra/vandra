package node

import (
	"net/netip"
	"slices"
	"testing"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/nodekit/lan"
	"github.com/openvandra/vandra/internal/app"
)

func TestServedAddrs(t *testing.T) {
	info := app.LANInfo{Enabled: true, URLs: []string{
		"http://laptop.local:7878/", "http://192.168.1.20:7878/", "http://10.0.0.5:7878/",
		"http://[fe80::1]:7878/", "http://192.168.1.20:7878/",
	}}
	want := []netip.AddrPort{netip.MustParseAddrPort("10.0.0.5:7878"), netip.MustParseAddrPort("192.168.1.20:7878")}
	if got := servedAddrs(info); !slices.Equal(got, want) {
		t.Fatalf("served %v", got)
	}
	info.Enabled = false
	if got := servedAddrs(info); got != nil {
		t.Fatalf("served %v while off", got)
	}
}

func TestDiscoveredNodeKnockLink(t *testing.T) {
	node := lan.Found{Name: "Example Node", NetworkName: "Example Network", Network: keywire.NetworkID{1}, Key: keywire.Key{2}, URL: "ws://192.168.1.20:7878/ws"}
	found := discoveredNode(node)
	invite, err := parseJoinInvite(found.Link)
	if err != nil || invite.url != node.URL || invite.network != node.Network || invite.remote != node.Key || invite.secret != nil {
		t.Fatalf("discovered link: %+v, %v", invite, err)
	}
	if found.Name != node.Name || found.NetworkName != node.NetworkName {
		t.Fatalf("lost discovery names: %+v", found)
	}
}
