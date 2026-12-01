package app

import (
	"context"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"github.com/Bowl42/vandra/internal/app/internal/uri"
	"math"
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

// listedStore runs then, once, right after the providers are first read.
type listedStore struct {
	state.Store
	then func()
}

func (s *listedStore) ReadRows(ctx context.Context, collection string, after uint64, limit, maxBytes int) (state.Page, error) {
	page, err := s.Store.ReadRows(ctx, collection, after, limit, maxBytes)
	if then := s.then; collection == providers && then != nil {
		s.then = nil
		then()
	}
	return page, err
}

func TestAKeyMadeLocalDuringAPullIsNotGiven(t *testing.T) {
	// The App does not run: no loop of its own reads the providers.
	a := New()
	a.Secrets = t.TempDir()
	store := &listedStore{Store: memStore()}
	srv := openState(a, store)
	save := func(m *apppb.SaveProvider) {
		if err := srv.Update(t.Context(), func(tx state.Tx) error { return a.saveProvider(tx, m) }); err != nil {
			t.Fatal(err)
		}
	}
	save(endpoint())
	turned := localEndpoint()
	turned.Secret = "sk-test-3333333333333333ijkl"
	// The save lands after the pull listed the provider as shared.
	store.then = func() { save(turned) }
	held, _, err := a.sharedProviders(t.Context())
	if err != nil || store.then != nil || len(held) != 0 {
		t.Fatalf("held %v, %v; saved during the read: %v", held, err, store.then == nil)
	}
}

func TestARenameAfterSharingAgainStaysNewerThanTheRemoval(t *testing.T) {
	one, two, oneNodes, twoNodes := newNodeFixtures(t, func(a *App) { a.Secrets = t.TempDir() })
	two.must("provider.save", endpoint())
	one.eventually("one takes it", func() bool { return one.heldKey(pid) == secret })
	oneNodes.setDown(true)
	twoNodes.setDown(true)
	two.must("provider.save", localEndpoint())
	one.saveAt(endpoint("m1"), time.Now().Add(time.Hour))
	oneNodes.setDown(false)
	twoNodes.setDown(false)
	two.app.pullAllProviders(two.ctx)
	one.eventually("one drops its edit", func() bool { return !one.holds(pid) })
	// Shared again, then renamed before two's clock reaches the removal.
	two.must("provider.save", endpoint())
	renamed := endpoint()
	renamed.Name = "Renamed"
	two.must("provider.save", renamed)
	two.app.pullAllProviders(two.ctx)
	one.app.pullAllProviders(one.ctx)
	if two.heldKey(pid) != secret || two.providerRow().GetName() != "Renamed" {
		t.Fatalf("two lost its provider: key %q", two.heldKey(pid))
	}
	one.eventually("one takes the renamed one", func() bool {
		_, ok := one.rows(providers)[pid]
		return ok && one.providerRow().GetName() == "Renamed" && one.heldKey(pid) == secret
	})
}

// saveAt saves m on f as changed at, as a Node whose clock is elsewhere.
func (f *fixture) saveAt(m *apppb.SaveProvider, at time.Time) {
	f.t.Helper()
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error { return f.app.saveProviderAt(tx, m, at.UnixMilli()) }); err != nil {
		f.t.Fatal(err)
	}
}

func TestSharingAgainOutrunsARemovalFromAClockAhead(t *testing.T) {
	one, two, oneNodes, twoNodes := newNodeFixtures(t, func(a *App) { a.Secrets = t.TempDir() })
	two.must("provider.save", endpoint())
	one.eventually("one takes it", func() bool { return one.heldKey(pid) == secret })
	oneNodes.setDown(true)
	twoNodes.setDown(true)
	two.must("provider.save", localEndpoint())
	// one, its clock an hour ahead, edits its copy meanwhile; two removes
	// it again at that time.
	one.saveAt(endpoint("m1"), time.Now().Add(time.Hour))
	oneNodes.setDown(false)
	twoNodes.setDown(false)
	two.app.pullAllProviders(two.ctx)
	one.eventually("one drops its edit", func() bool { return !one.holds(pid) })
	two.must("provider.save", endpoint())
	two.app.pullAllProviders(two.ctx)
	one.app.pullAllProviders(one.ctx)
	if two.heldKey(pid) != secret || two.providerRow().GetLocal() {
		t.Fatalf("two lost its provider: key %q", two.heldKey(pid))
	}
	one.eventually("one takes it again", func() bool { return one.heldKey(pid) == secret })
}

func TestARemovalOutrunsARowFromAClockAhead(t *testing.T) {
	one, two, _ := newSharingNodes(t)
	two.saveAt(endpoint(), time.Now().Add(time.Hour))
	one.eventually("one takes it", func() bool { return one.heldKey(pid) == secret })
	two.must("provider.delete", &apppb.DeleteProvider{Id: pid, Expected: two.providerRevision(pid)})
	one.app.pullAllProviders(one.ctx)
	two.app.pullAllProviders(two.ctx)
	if one.holds(pid) || two.holds(pid) {
		t.Fatalf("the removed provider stayed: one %v, two %v", one.holds(pid), two.holds(pid))
	}
}

func TestMovingALocalProviderKeepsDestinationSessionsAndIgnoresStaleRemoval(t *testing.T) {
	one, two, _ := newSharingNodes(t)
	one.must("provider.save", localEndpoint())
	// The destination session used this provider before it was kept elsewhere.
	two.must("provider.save", localEndpoint())
	two.must("session.create", &apppb.CreateSession{Agent: "gate", Id: sid, Cwd: t.TempDir(), Provider: pid, Model: "synthetic-model"})
	two.must("provider.delete", &apppb.DeleteProvider{Id: pid, Expected: two.providerRevision(pid)})
	// Moving enters a new key on the destination, retaining the provider id.
	moved := localEndpoint()
	moved.Secret = "synthetic-destination-key"
	two.must("provider.save", moved)
	one.must("provider.delete", &apppb.DeleteProvider{Id: pid, Expected: one.providerRevision(pid)})
	if err := two.app.srv.Update(two.ctx, func(tx state.Tx) error { return two.app.takeRemoved(tx, pid, time.Now().UnixMilli()+1000) }); err != nil {
		t.Fatal(err)
	}
	if got := two.session(sid); got.GetProvider() != pid {
		t.Fatalf("session lost provider: %v", got)
	}
	if err := two.app.srv.Update(two.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sid)
		if err != nil {
			return err
		}
		p, refused, err := two.app.turnProvider(tx, s)
		if err != nil || refused != "" || p == nil || p.ID != pid {
			t.Fatalf("moved provider unavailable: %v, %q, %v", p, refused, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !two.holds(pid) || one.holds(pid) {
		t.Fatal("provider did not move")
	}
}

func TestAPartialMoveConvertedToSharedSurvivesSync(t *testing.T) {
	one, two, oneNodes, twoNodes := newNodeFixtures(t, func(a *App) { a.Secrets = t.TempDir() })
	oneNodes.setDown(true)
	twoNodes.setDown(true)
	one.must("provider.save", endpoint())
	// The source previously withdrew its shared copy with a clock ahead.
	future := time.Now().Add(time.Hour).UnixMilli()
	if err := one.srv.Update(one.ctx, func(tx state.Tx) error {
		if err := one.app.saveProviderAt(tx, localEndpoint(), future-1); err != nil {
			return err
		}
		if err := putRemoved(tx, "bbbbbbbbbbbbbbbbbbbbbbbbbb", future); err != nil {
			return err
		}
		return putRemoved(tx, pid, future)
	}); err != nil {
		t.Fatal(err)
	}
	two.must("provider.save", localEndpoint())
	// Cleanup commits, but its outcome and any client-side state may be lost.
	one.must("provider.delete", &apppb.DeleteProvider{Id: pid, Expected: one.providerRevision(pid), PublishingShared: true})
	if _, kept := one.rows(providerRemoved)[pid]; kept || one.holds(pid) || len(one.rows(providerRemoved)) != 1 {
		t.Fatal("cleanup kept the source or its withdrawal")
	}
	// Publication is a separate later intent while the destination is offline.
	two.must("provider.save", endpoint())
	oneNodes.setDown(false)
	twoNodes.setDown(false)
	one.app.pullAllProviders(one.ctx)
	two.app.pullAllProviders(two.ctx)
	one.eventually("shared copy arrives", func() bool { return one.holds(pid) })
	one.app.pullAllProviders(one.ctx)
	two.app.pullAllProviders(two.ctx)
	if !one.holds(pid) || !two.holds(pid) || one.providerRow().GetLocal() || two.providerRow().GetLocal() {
		t.Fatal("stale local ownership removed the shared provider")
	}
	if one.heldKey(pid) != secret || two.heldKey(pid) != secret {
		t.Fatal("shared provider lost its key")
	}
}

func TestProviderCleanupRefusesAStaleRevision(t *testing.T) {
	f := newProvidedFixture(t)
	f.must("provider.save", endpoint())
	f.must("provider.save", localEndpoint())
	stale := f.providerRevision(pid)
	f.must("provider.save", localEndpoint())
	f.reject("conflict", "provider.delete", &apppb.DeleteProvider{Id: pid, Expected: stale, PublishingShared: true})
	if len(f.rows(providerRemoved)) != 1 || f.heldKey(pid) != secret || !f.holds(pid) {
		t.Fatal("stale cleanup changed the provider, its key, or its withdrawal")
	}
}

func TestProviderRevisionsUseOnlyNodeState(t *testing.T) {
	f := newProvidedFixture(t)
	future := time.Now().Add(time.Hour).UnixMilli()
	f.saveAt(endpoint(), time.UnixMilli(future))
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error { return putRemoved(tx, pid, future+1) }); err != nil {
		t.Fatal(err)
	}
	f.must("provider.save", endpoint())
	if f.providerRow().GetUpdatedMs() != future+2 {
		t.Fatal("publication did not supersede the Node's row and removal")
	}
	for _, at := range []int64{-1, math.MaxInt64} {
		err := f.srv.Update(f.ctx, func(tx state.Tx) error { return f.app.takeRemoved(tx, pid, at) })
		if err == nil || f.heldKey(pid) != secret {
			t.Fatal("invalid removal damaged the provider")
		}
		incoming := &apppb.SharedProvider{Provider: f.providerRow(), Secret: secret}
		incoming.Provider.UpdatedMs = at
		if err := f.srv.Update(f.ctx, func(tx state.Tx) error { return f.app.takeProvider(tx, incoming) }); err == nil {
			t.Fatal("invalid shared revision was accepted")
		}
	}
	f.must("provider.save", endpoint())
	if f.providerRow().GetUpdatedMs() != future+3 {
		t.Fatal("invalid sync revision changed Node stamping")
	}
}
