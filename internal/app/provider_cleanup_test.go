package app

import (
	"errors"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

func cleanupPair(t *testing.T) (a, b *fixture, fromB *testNodes) {
	a, b, fromA, fromB := newNodeFixtures(t, func(a *App) { a.Secrets = t.TempDir() })
	fromA.setDown(true)
	fromB.setDown(true)
	a.must("provider.save", localEndpoint())
	moved := localEndpoint()
	moved.Id = movedPID
	moved.MoveSource = &apppb.ProviderMoveSource{Node: fromB.other.ID.String(), Id: pid, Revision: a.providerRevision(pid)}
	b.must("provider.save", moved)
	return a, b, fromB
}

func TestProviderCleanupRetriesAfterReconnectAndSharedConversion(t *testing.T) {
	a, b, fromB := cleanupPair(t)
	retries := map[string]providerCleanupRetry{}
	now := time.Now()
	if err := b.app.cleanupProviderSources(b.ctx, retries, now); err != nil {
		t.Fatal(err)
	}
	retry := retries[movedPID]
	if retry.delay != cleanupFirst || !retry.next.After(now) {
		t.Fatal("offline cleanup did not back off")
	}
	if err := b.app.cleanupProviderSources(b.ctx, retries, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if retries[movedPID].next != retry.next {
		t.Fatal("cleanup retried before backoff elapsed")
	}
	shared := endpoint()
	shared.Id = movedPID
	b.must("provider.save", shared)
	if b.storedProvider(movedPID).GetMoveSource() == nil {
		t.Fatal("shared conversion lost pending cleanup")
	}
	held, _, err := b.app.sharedProviders(b.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if held[movedPID].GetProvider().GetMoveSource() != nil {
		t.Fatal("shared replica inherited destination cleanup")
	}
	fromB.setDown(false)
	if err := b.app.cleanupProviderSources(b.ctx, retries, retry.next); err != nil {
		t.Fatal(err)
	}
	b.eventually("source cleanup completed", func() bool { return !a.holds(pid) && b.storedProvider(movedPID).GetMoveSource() == nil })
	if b.heldKey(movedPID) != secret {
		t.Fatal("cleanup removed destination key")
	}
	// Losing an earlier successful response must be safe to retry.
	cl, err := fromB.Client(b.ctx, fromB.other.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cl.Query(b.ctx, "provider.cleanup", mustMarshal(&apppb.DeleteProvider{Id: pid, Expected: &apppb.ProviderRevision{UpdatedMs: 1}})); err != nil {
		t.Fatalf("completed cleanup was not idempotent: %v", err)
	}
}

func TestProviderCleanupStopsAtStaleRefusalOrDestinationRemoval(t *testing.T) {
	for _, removed := range []bool{false, true} {
		name := "stale source"
		if removed {
			name = "removed destination"
		}
		t.Run(name, func(t *testing.T) {
			a, b, fromB := cleanupPair(t)
			retries := map[string]providerCleanupRetry{}
			now := time.Now()
			if err := b.app.cleanupProviderSources(b.ctx, retries, now); err != nil {
				t.Fatal(err)
			}
			if removed {
				b.must("provider.delete", &apppb.DeleteProvider{Id: movedPID, Expected: b.providerRevision(movedPID)})
			} else {
				changed := localEndpoint()
				changed.Secret = "synthetic-new-source-key"
				a.must("provider.save", changed)
			}
			fromB.setDown(false)
			if err := b.app.cleanupProviderSources(b.ctx, retries, now.Add(cleanupMax)); err != nil {
				t.Fatal(err)
			}
			if len(retries) != 0 {
				t.Fatal("terminal cleanup retained backoff state")
			}
			if !a.holds(pid) {
				t.Fatal("cleanup deleted a changed source or outlived its destination")
			}
			if !removed && b.storedProvider(movedPID).GetMoveSource() != nil {
				t.Fatal("stale refusal kept pending cleanup")
			}
		})
	}
}

func TestProviderCleanupRejectsNonNodePeers(t *testing.T) {
	a := newProvidedFixture(t)
	a.must("provider.save", localEndpoint())
	_, err := (providerCleaner{a.app}).Query(a.ctx, keywire.Peer{}, mustMarshal(&apppb.DeleteProvider{Id: pid, Expected: a.providerRevision(pid)}))
	var rejected *state.Rejection
	if !errors.As(err, &rejected) || rejected.Code != "forbidden" || !a.holds(pid) {
		t.Fatal("non-Node peer could clean up a provider")
	}
}
