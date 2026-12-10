package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// newRelayNodes makes two Nodes of a Network; one's relays are fixed if
// fixedOne.
func newRelayNodes(t *testing.T, fixedOne bool) (one, two *fixture, oneNodes *testNodes) {
	made := 0
	one, two, oneNodes, _ = newNodeFixtures(t, func(a *App) {
		made++
		r := &testRelays{}
		if fixedOne && made == 1 {
			r.info = RelaysInfo{URLs: []string{"wss://own.example/"}, Fixed: true}
		}
		a.Relays = r
	})
	return one, two, oneNodes
}

func (f *fixture) relays() *testRelays { return f.app.Relays.(*testRelays) }

func (f *fixture) setRelays(urls ...string) error {
	_, err := relayQuery{a: f.app, set: true}.Query(f.ctx, keywire.Peer{Role: keywire.RoleMember}, mustMarshal(&apppb.SetRelays{Urls: urls}))
	return err
}

func TestTheNetworksRelaysFollowTheLastChangeOnEitherNode(t *testing.T) {
	one, two, _ := newRelayNodes(t, false)
	if err := two.setRelays("wss://a.example/", "wss://b.example/"); err != nil {
		t.Fatal(err)
	}
	one.eventually("one takes two's list", func() bool { return len(one.relays().urls()) == 2 })
	if err := one.setRelays("wss://a.example/"); err != nil {
		t.Fatal(err)
	}
	two.eventually("two takes one's removal", func() bool { return slices.Equal(two.relays().urls(), []string{"wss://a.example/"}) })
	// Asked again, and offered an older copy: the removal stands.
	one.app.pullAllRelays(one.ctx)
	two.app.pullAllRelays(two.ctx)
	held, _ := one.relays().SharedRelays()
	if err := one.app.takeRelays(SharedRelays{URLs: []string{"wss://a.example/", "wss://b.example/"}, ChangedMs: held.ChangedMs - 1}); err != nil {
		t.Fatal(err)
	}
	for _, f := range []*fixture{one, two} {
		if got := f.relays().urls(); !slices.Equal(got, []string{"wss://a.example/"}) {
			t.Fatalf("a removed relay came back: %v", got)
		}
	}
}

func TestANodeWithoutRelaysDoesNotClearAnothersAtFirst(t *testing.T) {
	held := SharedRelays{URLs: []string{"wss://a.example/"}}
	if relaysNewer(SharedRelays{}, held) || !relaysNewer(held, SharedRelays{}) {
		t.Fatal("an empty list won over one no device changed yet")
	}
}

func TestAFixedNodeNeitherSharesNorFollowsTheRelays(t *testing.T) {
	one, two, _ := newRelayNodes(t, true)
	if err := two.setRelays("wss://a.example/"); err != nil {
		t.Fatal(err)
	}
	one.app.pullAllRelays(one.ctx)
	two.app.pullAllRelays(two.ctx)
	if got := one.relays().urls(); !slices.Equal(got, []string{"wss://own.example/"}) {
		t.Fatalf("the fixed Node follows %v", got)
	}
	if got := two.relays().urls(); !slices.Equal(got, []string{"wss://a.example/"}) {
		t.Fatalf("the fixed Node's relays reached the other: %v", got)
	}
	if r := (*state.Rejection)(nil); !errors.As(one.setRelays("wss://b.example/"), &r) || r.Code != "unavailable" {
		t.Fatal("the fixed Node changed its relays")
	}
}

func TestRelaysFromAnotherNodeAreBounded(t *testing.T) {
	now := time.UnixMilli(1_800_000_000_000)
	manual := &apppb.RelaySource{Kind: apppb.RelaySourceKind_RELAY_SOURCE_KIND_MANUAL}
	worker := relaySourceRecord(map[string]CloudflareSource{"ws://c": testWorker}, "ws://c")
	relay := func(url string) *apppb.SharedRelay { return &apppb.SharedRelay{Url: url, Source: manual} }
	for name, m := range map[string]*apppb.SharedRelays{
		"too many":            {Relays: make([]*apppb.SharedRelay, MaxRelays+1)},
		"too long":            {Relays: []*apppb.SharedRelay{relay("wss://" + strings.Repeat("a", 115))}},
		"unknown source":      {Relays: []*apppb.SharedRelay{{Url: "ws://a"}}},
		"a hand-added Worker": {Relays: []*apppb.SharedRelay{{Url: "ws://a", Source: &apppb.RelaySource{Kind: manual.Kind, Cloudflare: worker.Cloudflare}}}},
		"a Worker of no name": {Relays: []*apppb.SharedRelay{{Url: "ws://a", Source: &apppb.RelaySource{Kind: worker.Kind,
			Cloudflare: &apppb.CloudflareSource{Account: worker.Cloudflare.Account, Script: "-x"}}}}},
		"a Worker in no account": {Relays: []*apppb.SharedRelay{{Url: "ws://a", Source: &apppb.RelaySource{Kind: worker.Kind,
			Cloudflare: &apppb.CloudflareSource{Account: "../x", Script: worker.Cloudflare.Script}}}}},
		"a Worker serving a malformed Network": {Relays: []*apppb.SharedRelay{{Url: "ws://a", Source: &apppb.RelaySource{Kind: worker.Kind,
			Cloudflare: &apppb.CloudflareSource{Account: worker.Cloudflare.Account, Script: worker.Cloudflare.Script, Networks: []string{strings.Repeat("AB", 32)}}}}}},
		"a Worker serving too many Networks": {Relays: []*apppb.SharedRelay{{Url: "ws://a", Source: &apppb.RelaySource{Kind: worker.Kind,
			Cloudflare: &apppb.CloudflareSource{Account: worker.Cloudflare.Account, Script: worker.Cloudflare.Script, Networks: manyNetworks(MaxWorkerNetworks + 1)}}}}},
		"far ahead": {Relays: []*apppb.SharedRelay{relay("ws://a")}, ChangedMs: now.Add(maxRelaySkew + time.Minute).UnixMilli()},
		"before 0":  {ChangedMs: -1},
	} {
		b, _ := proto.Marshal(m)
		if _, err := readSharedRelays(b, now); err == nil {
			t.Errorf("took a list %s", name)
		}
	}
	b, _ := proto.Marshal(&apppb.SharedRelays{Relays: []*apppb.SharedRelay{relay("ws://a"), {Url: "ws://c", Source: worker}}, ChangedMs: now.UnixMilli()})
	if s, err := readSharedRelays(b, now); err != nil || len(s.Cloudflare) != 1 || !s.Cloudflare["ws://c"].equal(testWorker) {
		t.Fatal(s, err)
	}
}

// testWorker serves another Network too, which goes wherever it goes.
var testWorker = CloudflareSource{Account: strings.Repeat("0a", 16), Script: "vandra-relay", Networks: []string{strings.Repeat("ef", 32)}}

func manyNetworks(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("%064x", i+1)
	}
	return out
}

func TestADeviceNeitherForgesNorStripsAWorker(t *testing.T) {
	r := &testRelays{info: RelaysInfo{URLs: []string{"wss://w.example/", "wss://a.example/"}, Cloudflare: map[string]CloudflareSource{"wss://w.example/": testWorker}}}
	f := &fixture{app: &App{Relays: r, relaysChanged: make(chan struct{}, 1)}, ctx: context.Background()}
	// Reordering retains the Worker source and the hand-added source.
	if err := f.setRelays("wss://a.example/", "wss://w.example/"); err != nil {
		t.Fatal(err)
	}
	if got := r.RelaysInfo().Cloudflare; len(got) != 1 || !got["wss://w.example/"].equal(testWorker) {
		t.Fatalf("sources after reorder: %v", got)
	}
	b, _ := relayQuery{a: f.app}.Query(f.ctx, keywire.Peer{Role: keywire.RoleMember}, nil)
	var row apppb.Relays
	if err := proto.Unmarshal(b, &row); err != nil || len(row.Sources) != 2 || row.Sources[1].GetCloudflare().GetAccount() != testWorker.Account {
		t.Fatalf("sources shown %v", row.Sources)
	}
	// Removed and added back, it is a relay added by hand.
	if err := f.setRelays("wss://a.example/"); err != nil {
		t.Fatal(err)
	}
	if err := f.setRelays("wss://a.example/", "wss://w.example/"); err != nil {
		t.Fatal(err)
	}
	if got := r.RelaysInfo().Cloudflare; len(got) != 0 {
		t.Fatalf("a removed Worker came back as one: %v", got)
	}
}

func TestOnlyTheNetworksNodesShareRelays(t *testing.T) {
	one, two, oneNodes := newRelayNodes(t, false)
	if err := two.setRelays("wss://a.example/"); err != nil {
		t.Fatal(err)
	}
	stranger, _ := keywire.GenerateKeypair()
	for name, peer := range map[string]keywire.Peer{
		"a device of the Network":  {Role: keywire.RoleMember, Key: stranger.Public},
		"a guest":                  {Role: keywire.RoleGuest, Key: stranger.Public},
		"a Node not on the roster": {Role: keywire.RoleOwner, Key: stranger.Public, Node: keywire.NodeID{9}},
	} {
		for query, src := range map[string]state.QuerySource{
			sharedRelaysQuery:  relaysSharer{two.app},
			relaysChangedQuery: relaysTold{two.app},
		} {
			_, err := src.Query(two.ctx, peer, nil)
			if r := (*state.Rejection)(nil); !errors.As(err, &r) || r.Code != "forbidden" {
				t.Errorf("%s asking %s: %v", name, query, err)
			}
		}
	}
	// Another Node shares the list but may not set it as a device does.
	cl, err := oneNodes.Client(one.ctx, oneNodes.other.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := cl.Command(one.ctx, [16]byte{1}, "relays.set", mustMarshal(&apppb.SetRelays{})); err == nil {
		t.Fatal("a Node set another's relays")
	}
	if got := two.relays().urls(); len(got) != 1 {
		t.Fatalf("two holds %v", got)
	}
}

func TestDowngradedRelayPrefixCannotReplaceFullList(t *testing.T) {
	full := SharedRelays{URLs: []string{"wss://one.example/", "wss://two.example/", "wss://three.example/", "wss://four.example/", "wss://five.example/"}, ChangedMs: 42}
	legacy := SharedRelays{URLs: full.URLs[:2], ChangedMs: full.ChangedMs}
	if relaysNewer(legacy, full) || !relaysNewer(full, legacy) {
		t.Fatal("bootstrap prefix won equal revision")
	}
	legacy.ChangedMs++
	if !relaysNewer(legacy, full) {
		t.Fatal("new legacy edit lost")
	}
}

func TestAnOlderNodesCopyKeepsAWorkersOtherNetworks(t *testing.T) {
	url := "wss://worker.example/"
	full := SharedRelays{URLs: []string{url}, ChangedMs: 42, Cloudflare: map[string]CloudflareSource{url: {Account: "a", Script: "s", Networks: []string{strings.Repeat("ab", 32)}}}}
	older := SharedRelays{URLs: full.URLs, ChangedMs: full.ChangedMs, Cloudflare: map[string]CloudflareSource{url: {Account: "a", Script: "s"}}}
	if relaysNewer(older, full) || !relaysNewer(full, older) {
		t.Fatal("a copy without the Worker's other Networks won an equal revision")
	}
}
