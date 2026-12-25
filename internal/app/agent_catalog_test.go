package app

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/openvandra/vandra/internal/apppb"
)

type accountedCatalogGate struct {
	catalogGate
	provider *atomic.Int32
}

func (g accountedCatalogGate) Account(context.Context) (*apppb.AgentAccount, *apppb.AgentRestrictions, error) {
	switch g.provider.Load() {
	case 0:
		return nil, nil, ErrSignedOut
	case 1:
		return &apppb.AgentAccount{Label: "first (sign-in)"}, nil, nil
	default:
		return &apppb.AgentAccount{Label: "first (sign-in), second (API key)"}, nil, nil
	}
}

func TestAccountChangesRefreshOwnCatalog(t *testing.T) {
	var provider atomic.Int32
	f := newFixtureWith(t, func(g *gate) Agent {
		return accountedCatalogGate{catalogGate{gate: g, catalog: func(context.Context) (*apppb.PluginModels, error) {
			catalog := &apppb.PluginModels{}
			if provider.Load() >= 1 {
				catalog = gatedCatalog("first")
			}
			if provider.Load() >= 2 {
				second := gatedCatalog("second")
				catalog.Models = append(catalog.Models, second.GetModels()...)
				catalog.OwnProviders = append(catalog.OwnProviders, second.GetOwnProviders()...)
			}
			return catalog, nil
		}}, &provider}
	})
	assertCatalog := func(state apppb.AgentState, ids []string) {
		t.Helper()
		f.eventually("account change is published with the refreshed catalog", func() bool {
			row := f.agentRow("gate")
			var models, providers []string
			for _, model := range row.GetModels() {
				models = append(models, model.GetId())
			}
			for _, p := range row.GetOwnProviders() {
				providers = append(providers, p.GetId())
			}
			return row.GetState() == state && slices.Equal(models, ids) && slices.Equal(providers, ids)
		})
	}
	assertCatalog(apppb.AgentState_AGENT_STATE_SIGNED_OUT, nil)
	provider.Store(1)
	f.app.queueAccountProbe("gate")
	assertCatalog(apppb.AgentState_AGENT_STATE_READY, []string{"first"})
	provider.Store(2)
	f.app.queueAccountProbe("gate")
	assertCatalog(apppb.AgentState_AGENT_STATE_READY, []string{"first", "second"})
	provider.Store(0)
	f.app.queueAccountProbe("gate")
	assertCatalog(apppb.AgentState_AGENT_STATE_SIGNED_OUT, nil)
}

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
		srv := openState(a, memStore())
		defer func() { _ = srv.Close() }()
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

func TestOwnCatalogAcceptsATypedModelBeforeDiscovery(t *testing.T) {
	f := newFixtureWith(t, func(g *gate) Agent {
		return catalogGate{gate: g, catalog: func(context.Context) (*apppb.PluginModels, error) {
			return &apppb.PluginModels{}, nil
		}}
	})
	start := &apppb.CreateSession{Agent: "gate", Id: sid, Cwd: t.TempDir(), Model: "not valid"}
	f.reject("invalid", "session.create", start)
	start.Model, start.Effort = "sample/one", "high"
	f.reject("invalid", "session.create", start)
	start.Effort = ""
	f.must("session.create", start)
	if !f.session(sid).GetCustomModel() {
		t.Fatal("the typed model was treated as a listed model")
	}
	f.must("session.send", send("first"))
	f.started("first")
	f.agent.release <- nil
	f.waitIdle(sid)
	equal(t, f.agent.models, "sample/one/")
}
