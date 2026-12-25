package node

import (
	"testing"
	"time"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/app"
)

func TestConnectionListKeepsMembersAndRelays(t *testing.T) {
	since := time.UnixMilli(1000)
	relay := "wss://relay.example"
	peers := []keywire.PeerState{
		{Peer: keywire.Peer{Key: keywire.Key{1}, Role: keywire.RoleOwner}, Path: keywire.Path{Kind: "direct"}, Since: since},
		{Peer: keywire.Peer{Key: keywire.Key{2}, Role: keywire.RoleMember}, Path: keywire.Path{Kind: "relayed", Via: relay}, Since: since},
		// A device still pairing is not shown.
		{Peer: keywire.Peer{Key: keywire.Key{3}}, Path: keywire.Path{Kind: "direct"}, Since: since},
	}
	relays := []keywire.RelayState{{URL: relay, Connected: true, Since: since}, {URL: "wss://down.example"}}
	got := connectionList(peers, relays)
	want := []app.ConnectionInfo{
		{Relay: relay, SinceMs: 1000},
		{Peer: keywire.Key{1}.String(), Path: app.PathDirect, SinceMs: 1000},
		{Peer: keywire.Key{2}.String(), Path: app.PathRelayed, Via: relay, SinceMs: 1000},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %+v, want %+v", got[i], want[i])
		}
	}
	many := make([]keywire.PeerState, maxPublishedConnections+10)
	for i := range many {
		many[i] = keywire.PeerState{Peer: keywire.Peer{Key: keywire.Key{byte(i), byte(i >> 8)}, Role: keywire.RoleMember}, Path: keywire.Path{Kind: "direct"}}
	}
	if got := connectionList(many, relays); len(got) != maxPublishedConnections || got[0].Relay != relay {
		t.Fatalf("bound not kept: %d", len(got))
	}
}
