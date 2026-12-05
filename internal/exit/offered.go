package exit

import (
	"context"
	"slices"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/bridge"
)

// maxNamedModel bounds the guest's model name echoed in a refusal.
const maxNamedModel = 128

// offers refuses model unless agent, through engine's provider or its own
// sign-in for nil, offers it by that very id. An agent lists its models by
// the ids its requests name, so none is translated: an alias it does not
// list is refused like any other name.
func (h Server) offers(ctx context.Context, agent string, engine *bridge.Provider, model string) error {
	if engine != nil {
		if !slices.Contains(engine.Models, model) {
			return notOffered(model)
		}
		return nil
	}
	models := h.Catalog.Models(ctx)[agent]
	if len(models) == 0 {
		return noModels(agent)
	}
	if !slices.ContainsFunc(models, func(m *apppb.Model) bool { return m.GetId() != "" && m.GetId() == model }) {
		return notOffered(model)
	}
	return nil
}

func noModels(agent string) error {
	return &state.Rejection{Code: "forbidden", Message: "this Exit lists no models for " + agent + " now; its host may need to check the agent's sign-in"}
}

func notOffered(model string) error {
	if len(model) > maxNamedModel {
		model = model[:maxNamedModel]
	}
	return &state.Rejection{Code: "forbidden", Message: "this Exit does not offer model " + model}
}
