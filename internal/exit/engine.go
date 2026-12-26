package exit

import (
	"context"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/bridge"
)

// engine resolves what answers a bridge here: agent, which must answer
// bridges, with this Node's provider id, nil for its own sign-in.
func (h Server) Resolve(ctx context.Context, agent, id string) (bridge.Engine, *bridge.Provider, error) {
	e := h.Engines.Engine(agent)
	if e == nil {
		return nil, nil, &state.Rejection{Code: "refused", Message: "no agent " + agent + " answers bridges on this Node"}
	}
	if err := h.Grants.Use(ctx, agent, id); err != nil {
		return nil, nil, err
	}
	if id == "" {
		return e, nil, nil
	}
	p, err := h.Providers.Resolve(ctx, agent, id)
	return e, p, err
}
