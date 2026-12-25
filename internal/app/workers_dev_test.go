package app

import (
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
)

func TestARelayOnAMisdirectedWorkersDevSaysSo(t *testing.T) {
	down := RelaysInfo{States: []keywire.RelayState{{URL: workerURL}, {URL: "wss://relay.example.test/"}}}
	a := cloudflareNode(t, &testRelays{}, &fakeDeployer{misdirected: true})
	a.relaysRow(down)
	for deadline := time.Now().Add(5 * time.Second); !a.relaysRow(down).WorkersDevMisdirected; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("a misdirected workers.dev never showed")
		}
	}
	for _, info := range []RelaysInfo{
		{States: []keywire.RelayState{{URL: workerURL, Connected: true}}},
		{States: []keywire.RelayState{{URL: "wss://relay.example.test/"}}},
	} {
		if a.relaysRow(info).WorkersDevMisdirected {
			t.Fatalf("misdirected with %+v", info.States)
		}
	}
}
