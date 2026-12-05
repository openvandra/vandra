package app

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/exit"
	"google.golang.org/protobuf/proto"
)

func TestRedeemedExitRefreshesAddressesThroughRelay(t *testing.T) {
	f := exitHost(t)
	var current atomic.Pointer[apppb.ExitOffer]

	f.host.current.Load().Reach = func() (*apppb.ExitOffer, error) { return current.Load(), nil }
	offer := proto.Clone(f.offer).(*apppb.ExitOffer)
	offer.Relays = []string{f.relayURL}
	current.Store(offer)
	replacement := httptest.NewServer(f.net)
	defer replacement.Close()
	caller, _, _, _ := newNodeFixtures(t, withBridges(t))
	allowed := exitTestAddresses(t, append(append([]string{replacement.URL}, offer.Endpoints...), offer.Relays...)...)
	if err := caller.app.addExit(caller.ctx, &apppb.AddExit{Offer: offer, InvitePrivate: f.private}, allowed); err != nil {
		t.Fatal(err)
	}
	var e *apppb.Exit
	if err := caller.app.eachEntity(caller.ctx, exits, func(b []byte) { e = &apppb.Exit{}; _ = proto.Unmarshal(b, e) }); err != nil {
		t.Fatal(err)
	}
	// Replace the direct listener while keeping the authenticated relay available.
	updated := proto.Clone(f.offer).(*apppb.ExitOffer)
	updated.Endpoints = []string{replacement.URL}
	updated.Relays = nil
	current.Store(updated)
	f.web.Close()
	ctx, cancel := context.WithTimeout(caller.ctx, 10*time.Second)
	defer cancel()
	cl, closeConn, err := caller.app.exitClient(ctx, e.Id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cl.Query(ctx, enginesQuery, nil); err != nil {
		t.Fatal(err)
	}
	closeConn()
	var saved *apppb.Exit
	if err := caller.app.srv.Update(ctx, func(tx state.Tx) error { var err error; saved, err = loadExit(tx, e.Id); return err }); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(saved.Host.Endpoints, updated.Endpoints) || len(saved.Host.Relays) != 0 {
		t.Fatal("connected host addresses were not persisted")
	}
	// With no saved relay left, this reconnect must use the refreshed direct port.
	cl, closeConn, err = caller.app.exitClient(ctx, e.Id)
	if err != nil {
		t.Fatal(err)
	}
	defer closeConn()
	if _, err := cl.Query(ctx, enginesQuery, nil); err != nil {
		t.Fatal(err)
	}
}

func TestExitAddressesRequireActiveGrantAndStayBounded(t *testing.T) {
	f := exitHost(t)
	q := exit.ReachQuery{Host: f.host.current.Load()}
	if _, err := q.Query(f.ctx, keywire.Peer{Role: keywire.RoleMember}, nil); err == nil {
		t.Fatal("non-grantee read addresses")
	}
	kp, share, peer := f.redeem(t)
	cl := f.client(t, kp, share)
	b, err := cl.Query(f.ctx, "exit.addresses", nil)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(b, &fields); err != nil {
		t.Fatal(err)
	}
	if len(fields) != 2 || fields["endpoints"] == nil || fields["relays"] == nil {
		t.Fatal("address query exposed non-address information")
	}
	if _, err := cl.Query(f.ctx, "exit.addresses", []byte("unexpected")); err == nil {
		t.Fatal("arguments accepted")
	}
	tooMany := exit.Addresses{Endpoints: make([]string, 17)}
	if tooMany.Validate() == nil {
		t.Fatal("unbounded endpoints accepted")
	}
	if err := f.host.current.Load().Revoke(hex.EncodeToString(peer.Guest.Share[:])); err != nil {
		t.Fatal(err)
	}
	if _, err := cl.Query(f.ctx, "exit.addresses", nil); err == nil {
		t.Fatal("revoked grant read addresses")
	}
}

func TestExitAddressKeepsLegacyBound(t *testing.T) {
	offer := &apppb.ExitOffer{Network: make([]byte, 32), HostKey: make([]byte, 32), Name: "Synthetic Exit"}
	for i := 0; i < 16; i++ {
		offer.Relays = append(offer.Relays, fmt.Sprintf("wss://relay-%d.example/", i))
	}
	if err := checkExitAddress(offer); err != nil {
		t.Fatal(err)
	}
	if err := (exit.Addresses{Relays: offer.Relays}).Validate(); err != nil {
		t.Fatal(err)
	}
	offer.Relays = append(offer.Relays, "wss://overflow.example/")
	if err := checkExitAddress(offer); err == nil {
		t.Fatal("unbounded Exit relays")
	}
	if err := (exit.Addresses{Relays: offer.Relays}).Validate(); err == nil {
		t.Fatal("unbounded refreshed Exit relays")
	}
}

func TestExitAddressRejectsDuplicateRelays(t *testing.T) {
	if err := (exit.Addresses{Relays: []string{"wss://relay.example/", "wss://relay.example/"}}).Validate(); err == nil {
		t.Fatal("duplicate relay accepted")
	}
	if err := (exit.Addresses{Endpoints: []string{"https://node.example/"}, Relays: func() []string {
		var urls []string
		for i := range 16 {
			urls = append(urls, fmt.Sprintf("wss://relay-%d.example/", i))
		}
		return urls
	}()}).Validate(); err == nil {
		t.Fatal("combined bound exceeded")
	}
}
