package app

import (
	"slices"
	"strings"
	"testing"
)

func TestTheRelaysCommandChangesTheNetworksList(t *testing.T) {
	one, two, _ := newRelayNodes(t, false)
	if err := one.setRelays("wss://a.example/"); err != nil {
		t.Fatal(err)
	}
	for _, req := range []string{"relays add wss://b.example/", "relays add wss://a.example/"} {
		if _, err := one.app.Control(one.ctx, req); err != nil {
			t.Fatal(req, err)
		}
	}
	want := []string{"wss://a.example/", "wss://b.example/"}
	two.eventually("two takes the added relay", func() bool { return slices.Equal(two.relays().urls(), want) })
	if _, err := two.app.Control(two.ctx, "relays remove wss://a.example/"); err != nil {
		t.Fatal(err)
	}
	one.eventually("one takes the removal", func() bool { return slices.Equal(one.relays().urls(), []string{"wss://b.example/"}) })
	if _, err := one.app.Control(one.ctx, "relays remove wss://a.example/"); err == nil {
		t.Fatal("removed a relay the Network does not have")
	}
}

func TestTheRelaysCommandLeavesFixedRelays(t *testing.T) {
	one, _, _ := newRelayNodes(t, true)
	_, err := one.app.Control(one.ctx, "relays add wss://b.example/")
	if err == nil || !strings.Contains(err.Error(), "--relay") {
		t.Fatalf("a fixed Node took a relay: %v", err)
	}
	if got := one.relays().urls(); !slices.Equal(got, []string{"wss://own.example/"}) {
		t.Fatalf("fixed relays changed: %v", got)
	}
}
