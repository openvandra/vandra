package app

import (
	"context"
	"errors"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/api"
	"github.com/openvandra/vandra/internal/apppb"
)

// memberClient connects a member device of p's Network to f's Node.
func memberClient(t *testing.T, p *nodePair, f *fixture) (*state.Client, context.Context) {
	t.Helper()
	node, err := keywire.New(keywire.Config{
		Domain: Domain, App: "vandra", Network: p.network, Keypair: p.k1, Signer: p.s1, Roster: p.roster,
		Limits: keywire.DefaultLimits(), Extensions: []keywire.Extension{f.srv.Extension()},
	})
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewServer(node)
	t.Cleanup(func() { _ = node.Close(); hs.Close() })
	if err := p.roster.Grant(p.s1, keywire.Grant{Kind: keywire.GrantNode, Name: "one", Endpoints: []string{"ws" + strings.TrimPrefix(hs.URL, "http")}}); err != nil {
		t.Fatal(err)
	}
	mk, _ := keywire.GenerateKeypair()
	if err := p.roster.Grant(p.s1, keywire.Grant{Kind: keywire.GrantMember, Noise: mk.Public, Name: "phone", Expires: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	devState, err := state.Open(t.Context(), state.Options{Store: memStore()})
	if err != nil {
		t.Fatal(err)
	}
	dev, err := keywire.New(keywire.Config{
		Domain: Domain, App: "vandra", Network: p.network, Keypair: mk, Roster: p.roster,
		Limits: keywire.DefaultLimits(), Extensions: []keywire.Extension{devState.Extension()},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dev.Close() })

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	cl, err := state.NewClient(state.ForPeer(dev, p.k1.Public), state.ClientOptions{RequestTimeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	for !dev.Connected(p.k1.Public) {
		if ctx.Err() != nil {
			t.Fatal("the device did not connect")
		}
		time.Sleep(time.Millisecond)
	}

	return cl, ctx
}

func TestPrivateCollectionsRefusedToMembersAndPublicAllowed(t *testing.T) {
	p := newNodePair(t)
	f := newFixture(t)
	cl, ctx := memberClient(t, p, f)

	// Internal collections and unknown names must be rejected (default "" is NoPeers).
	for _, col := range []string{
		sharePrivate, shareBlobs, terminalPrompts, natives, messages, inbox,
		ownsOff, ownHidden, agentIndex, projectCount, projectDefaultsCount,
		prepareIndex, providerRemoved, providerMoves, bridgeOffers,
		exitPreference, turnScans, sessionEdges, edgeState, "unknown-internal",
	} {
		sub, err := cl.Subscribe(ctx, col, nil)
		if err == nil {
			_, err = sub.Next(ctx)
			_ = sub.Close()
		}
		var failure *state.Failure
		if !errors.As(err, &failure) || failure.Code != "forbidden" {
			t.Fatalf("private collection %q: expected forbidden failure, got %v", col, err)
		}
	}

	// Explicit public collections (including renamed kebab-case ones and prefixes) succeed.
	for _, col := range []string{
		sessions, commands, routerSettingsName, childDefaults, projectDefaults,
		startSettings, voiceReachName, turnsOf(sid), queueCollection(sid), translationsOf(sid), modelCallsOf(sid),
	} {
		sub, err := cl.Subscribe(ctx, col, nil)
		if err != nil {
			t.Fatalf("public collection %q subscribe: %v", col, err)
		}
		b, err := sub.Next(ctx)
		_ = sub.Close()
		if err != nil || !b.Synced {
			t.Fatalf("public collection %q sync: err=%v synced=%v", col, err, b.Synced)
		}
	}
}

// A member device is refused what only the Network's Nodes call, whatever
// the handler would answer.
func TestNodeOnlyMethodsRefusedToMembers(t *testing.T) {
	p := newNodePair(t)
	f := newFixture(t)
	cl, ctx := memberClient(t, p, f)
	for _, name := range []string{actQuery, partyQuery, pullQuery, stampsQuery, routerChangedQuery, sharedCloudflareQuery} {
		_, err := cl.Query(ctx, name, nil)
		var failure *state.Failure
		if !errors.As(err, &failure) || failure.Code != "forbidden" {
			t.Fatalf("%s: expected forbidden, got %v", name, err)
		}
	}
	if _, err := cl.Query(ctx, listSessionsQuery, nil); err != nil {
		t.Fatalf("%s: %v", listSessionsQuery, err)
	}
}

// Runtime and compressed collections are declared, so none falls to the
// private, durable catch-all by being left out of api.proto.
func TestVolatileAndCompressedCollectionsAreDeclared(t *testing.T) {
	for _, name := range append(slices.Clone(Volatile), compressed...) {
		s, ok := api.Node.Surface(apppb.SurfaceKind_SURFACE_KIND_COLLECTION, name)
		if !ok || s.Name != name {
			t.Errorf("collection %q is not declared in api.proto", name)
		}
	}
}
