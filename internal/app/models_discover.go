package app

import (
	"context"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// ModelDiscoverer learns models on an explicit picker request. Models itself
// only reads the remembered catalog, so background catalog reads stay lazy.
type ModelDiscoverer interface {
	DiscoverModels(context.Context) error
}

// SessionModelSource learns the available choices when it opens a session.
// Models and AccountModels only read the learned catalog, without starting
// the agent. AccountModels never falls back to the default login.
type SessionModelSource interface {
	Modeled
	ModelDiscoverer
	AccountModels(ctx context.Context, providerID string) ([]*apppb.Model, error)
}

type modelDiscoverer struct{ a *App }

func (q modelDiscoverer) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	m := &apppb.DiscoverAgentModels{}
	if proto.Unmarshal(args, m) != nil || !validAgentID(m.GetAgent()) {
		return nil, invalid("malformed agent")
	}
	var off bool
	if err := q.a.update(ctx, func(tx state.Tx) error {
		mode, err := loadAntigravity(tx)
		if err == nil {
			off = antigravityOff(m.GetAgent(), usesACP(mode))
		}
		return err
	}); err != nil {
		return nil, err
	}
	if off {
		return nil, &state.Rejection{Code: "unavailable", Message: "Antigravity uses the other mode for new conversations"}
	}
	gen := q.a.gens.currentOf(m.GetAgent())
	if gen == nil {
		return nil, &state.Rejection{Code: "unavailable", Message: "agent is unavailable"}
	}
	discover, ok := as[ModelDiscoverer](gen.Agent)
	if !ok {
		return nil, nil
	}
	return nil, q.a.discoverModels(ctx, gen, discover)
}

func (a *App) discoverModels(ctx context.Context, gen *generation, discover ModelDiscoverer) error {
	ctx, cancel := context.WithTimeout(ctx, offerTimeout)
	defer cancel()
	if err := discover.DiscoverModels(ctx); err != nil {
		return err
	}
	gen.modelPoke.wake()
	// Discovery can reveal the first provider an agent can use.
	a.queueAccountProbe(gen.ID)
	return nil
}

// Only an explicit agent refresh should open a discovery session. Ordinary
// offer-loop wakes, including startup, continue to read the cache.
func (a *App) refreshSessionModels(tx state.Tx, filter string) {
	a.mu.Lock()
	run := a.runCtx
	a.mu.Unlock()
	if run == nil {
		return
	}
	for _, gen := range a.gens.all() {
		if filter != "" && filter != gen.ID {
			continue
		}
		if gen.sessionModels == nil {
			continue
		}
		off, err := ownOff(tx, gen.ID)
		if err != nil || off {
			continue
		}
		mode, err := loadAntigravity(tx)
		if err != nil || antigravityOff(gen.ID, usesACP(mode)) {
			continue
		}
		a.turns.Go(func() {
			ctx, cancel := context.WithTimeout(run, offerTimeout)
			defer cancel()
			held, err := a.gens.acquire(ctx, gen.ID)
			if err != nil {
				return
			}
			defer held.release()
			if held.generation == gen {
				_ = a.discoverModels(ctx, gen, gen.sessionModels)
			}
		})
	}
}
