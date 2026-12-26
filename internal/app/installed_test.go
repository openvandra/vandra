package app

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

// upgradedGate is an agent whose program, and the models it lists, an
// upgrade replaces.
type upgradedGate struct {
	*gate
	mu      sync.Mutex
	version string
	asked   int
}

func (g *upgradedGate) Installed() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.version
}

func (g *upgradedGate) Models(context.Context) ([]*apppb.Model, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.asked++
	return []*apppb.Model{{Id: "model", Name: g.version}}, nil
}

func (g *upgradedGate) upgrade(version string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.version = version
}

func TestAnUpgradedAgentIsAskedForItsModelsAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		g := &upgradedGate{gate: &gate{}, version: "1.0"}
		a := New(Offered{ID: "gate", Name: "Gate", Agent: g})
		srv := openState(a, memStore())
		defer func() { _ = srv.Close() }()
		defer func() { cancel(); a.turns.Wait() }()
		a.startGeneration(ctx, a.gens.currentOf("gate"))
		offered := func() (string, int) {
			synctest.Wait()
			a.mu.Lock()
			defer a.mu.Unlock()
			g.mu.Lock()
			defer g.mu.Unlock()
			return a.models["gate"][0].GetName(), g.asked
		}
		time.Sleep(time.Hour)
		if name, asked := offered(); name != "1.0" || asked != 1 {
			t.Fatalf("unchanged: %q asked %d times", name, asked)
		}
		g.upgrade("2.0")
		time.Sleep(offerInstalled)
		if name, asked := offered(); name != "2.0" || asked != 2 {
			t.Fatalf("upgraded: %q asked %d times", name, asked)
		}
	})
}
