package node

import (
	"testing"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/discovery"
	"github.com/openvandra/vandra/internal/app"
)

func TestPairingLinksUseConnectedRelayWithoutDiscoveryPage(t *testing.T) {
	id, err := loadIdentity(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	inv := keywire.Invite{ID: app.NewLinkID(), Secret: [32]byte{1}}
	bases := []string{"http://127.0.0.1:7878/"}
	relays := []keywire.RelayState{
		{URL: "wss://offline.example/"},
		{URL: "wss://127.0.0.1/", Connected: true},
		{URL: "wss://relay.example/", Connected: true},
	}
	for _, page := range []string{app.WebApp, "https://pair.example"} {
		var pages []discovery.RelayPage
		if page != app.WebApp {
			pages = append(pages, discovery.RelayPage{Relay: relays[2].URL, Page: page})
		}
		links := pairingLinks(bases, id, inv, "", false, relays, pages...)
		if len(links) != 1 {
			t.Fatalf("shared invite has %d links", len(links))
		}
		link, gotPage, err := app.ParseInviteLink(links[0])
		node, _ := id.Roster.NodeOf(id.Keypair.Public)
		if err != nil || gotPage != page || link.At != "" || link.Via != relays[2].URL || link.Relay != [16]byte(node) {
			t.Fatalf("unexpected shared route: page %q, at %q, via %q, parse error %v", gotPage, link.At, link.Via, err)
		}
	}
	if got := pairingLinks(bases, id, inv, "", false, relays[:2]); len(got) != 0 {
		t.Fatalf("shared invite without a route has %d links", len(got))
	}
}
