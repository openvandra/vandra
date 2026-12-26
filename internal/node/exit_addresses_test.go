package node

import (
	"fmt"
	"github.com/openvandra/vandra/internal/exit"
	"testing"
)

func TestExitOffersKeepRelaysWithinLegacyAddressBound(t *testing.T) {
	var relays []string
	for i := range 256 {
		relays = append(relays, fmt.Sprintf("wss://relay-%d.example/", i))
	}
	endpoints := []string{"https://node.example/"}
	for _, count := range []int{5, 16, 256} {
		offeredEndpoints, offeredRelays := exitOfferAddresses(endpoints, relays[:count])
		if len(offeredEndpoints) != len(endpoints) || len(offeredRelays) != min(count, 16-len(endpoints)) || len(offeredEndpoints)+len(offeredRelays) > 16 {
			t.Fatal("incompatible offer")
		}
		if err := (exit.Addresses{Endpoints: offeredEndpoints, Relays: offeredRelays}).Validate(); err != nil {
			t.Fatal(err)
		}
	}
	if len(relays) != 256 {
		t.Fatal("registration list changed")
	}
}

func TestExitOffersReserveRelaySlotsWithManyEndpoints(t *testing.T) {
	endpoints := make([]string, 20)
	for i := range endpoints {
		endpoints[i] = fmt.Sprintf("https://node-%d.example/", i)
	}
	relays := []string{"wss://relay-0.example/", "wss://relay-1.example/", "wss://relay-2.example/"}
	for count := range 4 {
		offeredEndpoints, offeredRelays := exitOfferAddresses(endpoints, relays[:count])
		if len(offeredEndpoints) != 16-min(2, count) || len(offeredRelays) != min(2, count) {
			t.Fatalf("relay count %d: got %d endpoints and %d relays", count, len(offeredEndpoints), len(offeredRelays))
		}
		if err := (exit.Addresses{Endpoints: offeredEndpoints, Relays: offeredRelays}).Validate(); err != nil {
			t.Fatal(err)
		}
	}
}
