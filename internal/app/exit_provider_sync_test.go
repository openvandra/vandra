package app

import (
	"context"
	"testing"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

type syncingExitHost struct {
	ExitHost
	updates chan []ExitProvider
}

func (h *syncingExitHost) SyncProviders(ctx context.Context, p []ExitProvider) error {
	select {
	case h.updates <- p:
	case <-ctx.Done():
		return ctx.Err()
	}
	return nil
}
func (h *syncingExitHost) Grants(context.Context) ([]*apppb.ExitGrant, error) { return nil, nil }

func TestExitProvidersFollowDeletionWithoutUIQueries(t *testing.T) {
	h := &syncingExitHost{updates: make(chan []ExitProvider, 32)}
	f, _ := newMessagingFixture(t, withBridges(t), func(a *App) {
		a.gens.register(Offered{ID: "claude", Name: "Synthetic", Agent: a.agent("gate")}, "")
		a.ExitHost = h
	})
	f.must("provider.save", endpoint("synthetic-model"))
	wait := func(want int) {
		t.Helper()
		for {
			select {
			case p := <-h.updates:
				if len(p) == want {
					return
				}
			case <-f.ctx.Done():
				t.Fatal("provider change not propagated")
			}
		}
	}
	wait(1)
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error { return f.app.removeProvider(tx, pid) }); err != nil {
		t.Fatal(err)
	}
	wait(0)
}
