package node

import (
	"maps"
	"testing"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/discovery"
	"github.com/Bowl42/vandra/internal/app"
)

func TestPairingLinksOfferHostedAppOnlyWithReachableRoute(t *testing.T) {
	id, err := loadIdentity(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	invite := keywire.Invite{ID: [16]byte{1}}
	local := []string{"http://127.0.1.2:7878/", "https://[::ffff:127.0.0.1]/", "http://desk.local:7878/"}
	check := func(bases []string, pages []discovery.RelayPage, want map[string]string) {
		t.Helper()
		got := map[string]string{}
		for _, link := range pairingLinks(bases, id, invite, "", pages...) {
			parsed, page, err := app.ParseInviteLink(link)
			if err != nil {
				t.Fatal(err)
			}
			got[page] = parsed.At + parsed.Via
		}
		if !maps.Equal(got, want) {
			t.Fatalf("routes: got %v, want %v", got, want)
		}
	}
	direct := map[string]string{
		"http://127.0.1.2:7878":      "http://127.0.1.2:7878",
		"https://[::ffff:127.0.0.1]": "https://[::ffff:127.0.0.1]",
		"http://desk.local:7878":     "http://desk.local:7878",
	}
	check(local, nil, direct)
	direct["https://desk.example"] = "https://desk.example"
	direct[app.WebApp] = "https://desk.example"
	check(append(local, "https://desk.example/"), nil, direct)
	delete(direct, app.WebApp)
	direct["https://relay.example"] = "wss://relay.example/"
	check(append(local, "https://desk.example/"), []discovery.RelayPage{{
		Page: "https://relay.example/", Relay: "wss://relay.example/",
	}}, direct)
}
