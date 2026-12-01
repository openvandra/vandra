package app

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"github.com/Bowl42/vandra/internal/app/internal/uri"
	"google.golang.org/protobuf/proto"
)

func newSharingNodes(t *testing.T) (one, two *fixture, oneNodes *testNodes) {
	one, two, oneNodes, _ = newNodeFixtures(t, func(a *App) { a.Secrets = filepath.Join(t.TempDir(), "secrets") })
	return one, two, oneNodes
}

// heldKey is the key f keeps for provider id, empty if none.
func (f *fixture) heldKey(id string) string {
	b, err := os.ReadFile(f.keyPath(id))
	if err != nil {
		return ""
	}
	return string(b)
}

func (f *fixture) eventually(what string, ok func() bool) {
	f.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); {
		if time.Now().After(deadline) {
			f.t.Fatal("never: " + what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestASharedProviderFollowsItsLastChangeToEveryNode(t *testing.T) {
	one, two, _ := newSharingNodes(t)
	two.must("provider.save", endpoint("m1"))
	// The key and the row are written apart: wait for both.
	one.eventually("one takes two's provider", func() bool {
		return one.heldKey(pid) == secret && one.providerRow().GetUpdatedMs() == two.providerRow().GetUpdatedMs()
	})
	if got := one.providerRow(); got.GetName() != "Relay" || !proto.Equal(got.GetTarget(), two.providerRow().GetTarget()) ||
		!slices.Equal(got.GetDialects(), []string{dMessages, dResponses}) || got.GetModels()[dResponses].GetIds()[0] != "m1" ||
		got.GetUpdatedMs() != two.providerRow().GetUpdatedMs() {
		t.Fatalf("one holds %v", got)
	}
	// A relay turned into a catalogued provider, through one dialect.
	edit := endpoint()
	edit.Target = catalogTarget(&apppb.CatalogTarget{Provider: "alibaba", Site: "intl", Region: "ap-southeast-1",
		Endpoints: map[string]string{dMessages: "workspace_anthropic_ap-southeast-1"}, Variables: map[string]string{"workspace_id": "ws-synthetic"}})
	edit.Dialects, edit.Models = []string{dMessages}, map[string]*apppb.ModelIds{dMessages: {Ids: []string{"m2"}}}
	edit.Secret = "sk-test-1111111111111111abcd"
	one.must("provider.save", edit)
	// The key and the row are written apart: wait for both. The old row
	// has models of both dialects too, so wait for the edit's target.
	two.eventually("two takes one's edit", func() bool {
		return two.heldKey(pid) == edit.Secret && proto.Equal(two.providerRow().GetTarget(), edit.GetTarget())
	})
	if got := two.providerRow(); !proto.Equal(got.GetTarget(), edit.GetTarget()) || !slices.Equal(got.GetDialects(), edit.GetDialects()) ||
		got.GetModels()[dMessages].GetIds()[0] != "m2" || len(got.GetModels()) != 1 {
		t.Fatalf("two holds %v", got)
	}
}

func TestARemovedProviderIsNotGivenBack(t *testing.T) {
	one, two, _ := newSharingNodes(t)
	two.must("provider.save", endpoint())
	one.eventually("one takes it", func() bool { return one.heldKey(pid) != "" })
	one.must("provider.delete", &apppb.DeleteProvider{Id: pid, Expected: one.providerRevision(pid)})
	two.eventually("two removes it", func() bool { _, ok := two.rows(providers)[pid]; return !ok && two.heldKey(pid) == "" })
	// Both ask each other again: the removal stands.
	one.app.pullAllProviders(one.ctx)
	two.app.pullAllProviders(two.ctx)
	if _, ok := one.rows(providers)[pid]; ok {
		t.Fatal("the removed provider came back")
	}
}

func TestANodeOutOfReachCatchesUp(t *testing.T) {
	one, two, oneNodes := newSharingNodes(t)
	oneNodes.setDown(true)
	two.must("provider.save", endpoint())
	time.Sleep(2 * syncSettle)
	oneNodes.setDown(false)
	// As every few minutes.
	signal(one.app.providersPull)
	one.eventually("one catches up", func() bool { return one.heldKey(pid) == secret })
}

func TestAnAccountIsSharedAndABridgeIsNot(t *testing.T) {
	one, two, oneNodes := newSharingNodes(t)
	account := &apppb.SaveProvider{Id: pid, Name: "Mine", Kind: apppb.ProviderKind_PROVIDER_KIND_ACCOUNT, Secret: secret}
	two.must("provider.save", account)
	one.eventually("one takes two's account", func() bool { return one.heldKey(pid) == secret })
	bridge := uri.NewID().String()
	two.must("provider.save", &apppb.SaveProvider{Id: bridge, Name: "There", Kind: apppb.ProviderKind_PROVIDER_KIND_BRIDGE, Node: oneNodes.self.String(), Engine: "gate"})
	one.app.pullAllProviders(one.ctx)
	if _, ok := one.rows(providers)[bridge]; ok || one.heldKey(bridge) != "" {
		t.Fatal("a bridge reached another Node")
	}
	// Even asked for by id, by a Node of the Network.
	got, err := providerPuller{two.app}.Query(two.ctx, keywire.Peer{Role: keywire.RoleOwner, Node: oneNodes.self},
		mustMarshal(&apppb.PullProviders{Ids: []string{bridge}}))
	if err != nil || len(got) != 0 {
		t.Fatalf("pulled a bridge: %d bytes, %v", len(got), err)
	}
}

func TestOnlyTheNetworksNodesReadSharedKeys(t *testing.T) {
	_, two, _ := newSharingNodes(t)
	two.must("provider.save", endpoint())
	pull := mustMarshal(&apppb.PullProviders{Ids: []string{pid}})
	stranger, _ := keywire.GenerateKeypair()
	for name, peer := range map[string]keywire.Peer{
		"a device of the Network":  {Role: keywire.RoleMember, Key: stranger.Public},
		"a guest":                  {Role: keywire.RoleGuest, Key: stranger.Public},
		"a Node not on the roster": {Role: keywire.RoleOwner, Key: stranger.Public, Node: keywire.NodeID{9}},
	} {
		for query, src := range map[string]state.QuerySource{
			stampsQuery:  providerStamper{two.app},
			pullQuery:    providerPuller{two.app},
			changedQuery: providersTold{two.app},
		} {
			_, err := src.Query(two.ctx, peer, pull)
			if r := (*state.Rejection)(nil); !errors.As(err, &r) || r.Code != "forbidden" {
				t.Errorf("%s asking %s: %v", name, query, err)
			}
		}
	}
}

func TestASharedEndpointTakingNoKeyReachesTheOtherNodesSo(t *testing.T) {
	one, two, _ := newSharingNodes(t)
	two.must("provider.save", keyless())
	one.eventually("one takes it", func() bool {
		return one.storedProvider(pid).GetNoKey() && one.heldKey(pid) == noKeySecret
	})
}
