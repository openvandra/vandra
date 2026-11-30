package app

import (
	"testing"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"github.com/Bowl42/vandra/internal/app/internal/uri"
	"google.golang.org/protobuf/proto"
)

func localEndpoint() *apppb.SaveProvider {
	m := endpoint()
	m.Local = true
	return m
}

// holds tells whether f has a row or a key for provider id.
func (f *fixture) holds(id string) bool {
	_, ok := f.rows(providers)[id]
	return ok || f.heldKey(id) != ""
}

func TestALocalProviderAndItsKeyStayOnItsNode(t *testing.T) {
	one, two, oneNodes := newSharingNodes(t)
	two.must("provider.save", localEndpoint())
	account := uri.NewID().String()
	two.must("provider.save", &apppb.SaveProvider{Id: account, Name: "Mine", Kind: apppb.ProviderKind_PROVIDER_KIND_ACCOUNT, Secret: secret, Local: true})
	one.app.pullAllProviders(one.ctx)
	if one.holds(pid) || one.holds(account) {
		t.Fatal("a local provider reached another Node")
	}
	// Even asked for by id, by a Node of the Network.
	got, err := providerPuller{two.app}.Query(two.ctx, keywire.Peer{Role: keywire.RoleOwner, Node: oneNodes.self},
		mustMarshal(&apppb.PullProviders{Ids: []string{pid, account}}))
	if err != nil || len(got) != 0 {
		t.Fatalf("pulled a local provider: %d bytes, %v", len(got), err)
	}
}

func TestAProviderTurnedLocalLeavesTheOtherNodesAndComesBackShared(t *testing.T) {
	one, two, _ := newSharingNodes(t)
	two.must("provider.save", endpoint())
	one.eventually("one takes it", func() bool { return one.heldKey(pid) == secret })
	turned := localEndpoint()
	turned.Secret = ""
	two.must("provider.save", turned)
	one.eventually("one drops its copy", func() bool { return !one.holds(pid) })
	// Both ask each other again: it stays on two alone, key included.
	one.app.pullAllProviders(one.ctx)
	two.app.pullAllProviders(two.ctx)
	if one.holds(pid) || !two.providerRow().GetLocal() || two.heldKey(pid) != secret {
		t.Fatalf("one holds it: %v; two holds %v", one.holds(pid), two.providerRow())
	}
	two.must("provider.save", endpoint())
	one.eventually("shared again, one takes it", func() bool { return one.heldKey(pid) == secret })
}

func TestAnEditElsewhereDoesNotUndoKeepingAProviderLocal(t *testing.T) {
	one, two, oneNodes, twoNodes := newNodeFixtures(t, func(a *App) { a.Secrets = t.TempDir() })
	two.must("provider.save", endpoint())
	one.eventually("one takes it", func() bool { return one.heldKey(pid) == secret })
	oneNodes.setDown(true)
	twoNodes.setDown(true)
	two.must("provider.save", localEndpoint())
	time.Sleep(5 * time.Millisecond)
	// Before one hears of it, it changes its copy, key included.
	edit := endpoint()
	edit.Secret = "sk-test-2222222222222222efgh"
	one.must("provider.save", edit)
	oneNodes.setDown(false)
	twoNodes.setDown(false)
	two.app.pullAllProviders(two.ctx)
	one.app.pullAllProviders(one.ctx)
	one.eventually("one drops its edit", func() bool { return !one.holds(pid) })
	if !two.providerRow().GetLocal() || two.heldKey(pid) != secret {
		t.Fatalf("two holds %v, key %q", two.providerRow(), two.heldKey(pid))
	}
}

func TestABridgeCannotBeMarkedLocal(t *testing.T) {
	_, two, oneNodes := newSharingNodes(t)
	bridge := &apppb.SaveProvider{Id: pid, Name: "There", Kind: apppb.ProviderKind_PROVIDER_KIND_BRIDGE, Node: oneNodes.self.String(), Engine: "gate", Local: true}
	two.reject("invalid", "provider.save", bridge)
	bridge.Local = false
	two.must("provider.save", bridge)
}

func TestAKeyMadeLocalDuringAPullIsNotGiven(t *testing.T) {
	_, two, oneNodes := newSharingNodes(t)
	two.must("provider.save", endpoint())
	turned := localEndpoint()
	turned.Secret = "sk-test-3333333333333333ijkl"
	// The save lands after the pull listed the provider as shared.
	providersListed = func() {
		providersListed = func() {}
		two.must("provider.save", turned)
	}
	t.Cleanup(func() { providersListed = func() {} })
	b, err := providerPuller{two.app}.Query(two.ctx, keywire.Peer{Role: keywire.RoleOwner, Node: oneNodes.self},
		mustMarshal(&apppb.PullProviders{Ids: []string{pid}}))
	got := &apppb.SharedProviders{}
	if err != nil || proto.Unmarshal(b, got) != nil || len(got.GetProviders()) != 0 {
		t.Fatalf("pulled %v, %v", got.GetProviders(), err)
	}
}
