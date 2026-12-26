package node

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app"
)

func syntheticInvite() app.InviteLink {
	return app.InviteLink{Network: [32]byte{1}, ID: [16]byte{3}, Key: [32]byte{2}, Secret: make([]byte, 32), At: "https://node.example.test:8443"}
}

// A Node joins where the invite says its Node is, or the page its twin
// is on, or through the relay it names.
func TestJoinInvitesSayWhereTheNodeIs(t *testing.T) {
	inv := syntheticInvite()
	at := inv
	at.At = ""
	knock := inv
	knock.Secret = nil
	for link, want := range map[string]string{
		inv.String():                        "wss://node.example.test:8443/ws",
		inv.Twin("https://other.example"):   "wss://node.example.test:8443/ws",
		at.Twin("http://192.0.2.1:7878/"):   "ws://192.0.2.1:7878/ws",
		knock.Twin("http://192.0.2.1:7878"): "wss://node.example.test:8443/ws",
	} {
		got, err := parseJoinInvite(link)
		if err != nil || got.url != want || got.network != inv.Network || got.remote != inv.Key {
			t.Fatalf("%s: %+v %v", link, got, err)
		}
	}
	relayed := syntheticInvite()
	relayed.At, relayed.Via, relayed.Relay = "", "wss://relay.example.test", [16]byte{4}
	if got, err := parseJoinInvite(relayed.Twin("https://pair.example")); err != nil || got.url != "wss://relay.example.test" || got.relay != [16]byte{4} {
		t.Fatalf("relayed: %+v %v", got, err)
	}
	if got, _ := parseJoinInvite(knock.String()); got.secret != nil {
		t.Fatal("a knock carried a secret")
	}
}

func TestJoinRefusesLinksItCannotFollow(t *testing.T) {
	nowhere := syntheticInvite()
	nowhere.At = ""
	for link, want := range map[string]string{
		"":                                   "malformed invite",
		"https://node.example.test/#pair=00": "malformed invite",
		"vandra://relays/relay.example.test": "malformed invite",
		strings.Replace(syntheticInvite().String(), "https%3A", "file%3A", 1): "malformed invite",
		nowhere.String(): "does not say",
		"vandra://networks/" + strings.Repeat("a", 52) + "/meetings/x": "newer Vandra",
	} {
		dir := filepath.Join(t.TempDir(), "missing")
		if err := Join(context.Background(), JoinConfig{Dir: dir}, link); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("invite %q: %v, want %q", link, err, want)
		}
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("a refused invite wrote state")
		}
	}
}
