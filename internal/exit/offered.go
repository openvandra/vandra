package exit

import (
	"context"
	"slices"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
)

// maxNamedModel bounds the guest's model name echoed in a refusal.
const maxNamedModel = 128

// offers refuses model unless agent, through engine's provider or its own
// sign-in for nil, offers it by that very name. An agent lists its models
// by the names its own picker gives them, as "opus", and a borrower's
// requests name the one picked, so none is translated: what that name
// means is the agent's here, and a name it does not list is refused.
func (h Server) offers(ctx context.Context, agent string, engine *bridge.Provider, model string) error {
	if engine != nil {
		if !slices.Contains(engine.Models, model) {
			return notOffered(model)
		}
		return nil
	}
	models, err := h.listed(ctx, agent)
	if err != nil {
		return err
	}
	if len(models) == 0 {
		return noModels(agent)
	}
	if !slices.ContainsFunc(models, func(m *apppb.Model) bool { return m.GetId() != "" && m.GetId() == model }) {
		return notOffered(model)
	}
	return nil
}

// catalogPoll is how often a turn waiting on a catalog still being read
// looks again.
const catalogPoll = 100 * time.Millisecond

// listed is agent's catalog. One listing none before CatalogBy is still
// being read, as by an Exit just started: the turn waits for it, until
// then or its own end, rather than being refused a model the Exit will
// list a moment later.
func (h Server) listed(ctx context.Context, agent string) ([]*apppb.Model, error) {
	for {
		models := h.Catalog.Models(ctx)[agent]
		if len(models) > 0 || !time.Now().Before(h.CatalogBy) {
			return models, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(min(catalogPoll, time.Until(h.CatalogBy))):
		}
	}
}

func noModels(agent string) error {
	return &state.Rejection{Code: "forbidden", Message: "this Exit lists no models for " + agent + " now; its host may need to check the agent's sign-in"}
}

func notOffered(model string) error {
	if len(model) > maxNamedModel {
		model = model[:maxNamedModel]
	}
	return modelNotOffered{&state.Rejection{Code: "forbidden", Message: "this Exit does not offer model " + model}}
}

// modelNotOffered is a refusal of a model the Exit does not offer, which a
// borrower is told as such, for its agent to pick another.
type modelNotOffered struct{ *state.Rejection }

func (e modelNotOffered) Unwrap() error { return e.Rejection }
