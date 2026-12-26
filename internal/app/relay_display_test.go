package app

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestRelayControlKeepsPrivateURLsOutOfReplies(t *testing.T) {
	const raw = "wss://relay.example.test:8443/private?key=value"
	const host = "relay.example.test:8443"
	r := &testRelays{}
	a := &App{Relays: r, relaysChanged: make(chan struct{}, 1)}
	reply, err := a.Control(t.Context(), "relays add "+raw)
	if err != nil || reply != "added "+host || !slices.Equal(r.urls(), []string{raw}) {
		t.Fatalf("add: %q, %v, stored %v", reply, err, r.urls())
	}
	reply, err = a.Control(t.Context(), "relays")
	var rows []RelayStatus
	if err != nil || json.Unmarshal([]byte(reply), &rows) != nil || len(rows) != 1 || rows[0].Host != host || strings.Contains(reply, "private") {
		t.Fatalf("list: %q, %v", reply, err)
	}
	reply, err = a.Control(t.Context(), "relays remove "+raw)
	if err != nil || reply != "removed "+host || len(r.urls()) != 0 {
		t.Fatalf("remove: %q, %v", reply, err)
	}
	if _, err := a.Control(t.Context(), "relays remove "+raw); err == nil || strings.Contains(err.Error(), "private") {
		t.Fatalf("missing relay: %v", err)
	}
}

func TestRelayStatusMatchesBeforeRedaction(t *testing.T) {
	const first = "wss://[::1]:8443/first"
	const second = "wss://[::1]:8443/second"
	rows := relayStatuses(RelaysInfo{
		URLs:       []string{first, second},
		Cloudflare: map[string]CloudflareSource{second: {}},
		States: []keywire.RelayState{
			{URL: second, Connected: true, RTT: time.Millisecond},
			{URL: first, LastError: `Get "https://user@[::1]:8443/first?key=value": timeout`},
		},
	})
	if rows[0].Host != "[::1]:8443" || rows[0].Error != `Get "[::1]:8443": timeout` || rows[0].Cloudflare || !rows[1].Cloudflare || !rows[1].Connected || rows[1].RTTMs != 1 {
		t.Fatalf("relay status: %+v", rows)
	}
	if got := exitInfo(&apppb.Exit{}, &apppb.ExitStatus{Via: second}); got.Via != "[::1]:8443" {
		t.Fatalf("exit via %q", got.Via)
	}
}
