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
	ctx, cancel := context.WithTimeout(ctx, offerTimeout)
	defer cancel()
	if err := discover.DiscoverModels(ctx); err != nil {
		return nil, err
	}
	gen.modelPoke.wake()
	// Discovery can reveal the first provider an agent can use.
	q.a.queueAccountProbe(gen.ID)
	return nil, nil
}
