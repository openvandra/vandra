package app

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/Bowl42/vandra/internal/apppb"
)

type catalogGate struct {
	*gate
	catalog func(context.Context) (*apppb.PluginModels, error)
}

func (g catalogGate) Models(context.Context) ([]*apppb.Model, error) { return nil, nil }
func (g catalogGate) ModelCatalog(ctx context.Context) (*apppb.PluginModels, error) {
	return g.catalog(ctx)
}
func gatedCatalog(id string) *apppb.PluginModels {
	return &apppb.PluginModels{Models: []*apppb.Model{{Id: id}}, OwnProviders: []*apppb.AgentOwnProvider{{Id: id, Models: []string{id}}}}
}
func TestRetiredCatalogCannotOverwriteReplacement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		release := make(chan struct{})
		old := catalogGate{gate: &gate{}, catalog: func(ctx context.Context) (*apppb.PluginModels, error) {
			<-ctx.Done()
			<-release
			return gatedCatalog("old"), nil
		}}
		a := New(Offered{ID: "gate", Name: "Gate", Agent: old})
		openState(a, memStore())
		defer func() { cancel(); a.turns.Wait() }()
		a.startGeneration(ctx, a.gens.currentOf("gate"))
		synctest.Wait()
		next := catalogGate{gate: &gate{}, catalog: func(context.Context) (*apppb.PluginModels, error) { return gatedCatalog("new"), nil }}
		gen, retired := a.gens.register(Offered{ID: "gate", Name: "Gate", Agent: next}, "")
		a.gens.stopped(retired)
		a.startGeneration(ctx, gen)
		synctest.Wait()
		close(release)
		synctest.Wait()
		a.mu.Lock()
		got := a.models["gate"][0].GetId()
		provider := a.ownProviders["gate"][0].GetId()
		a.mu.Unlock()
		if provider != "new" {
			t.Fatalf("retired provider overwrote replacement: got %q, want new", provider)
		}
		if got != "new" {
			t.Fatalf("retired catalog overwrote replacement: got %q, want new", got)
		}
	})
}
