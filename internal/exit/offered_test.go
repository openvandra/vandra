package exit

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/bridge"
)

type syntheticCatalog struct {
	models   map[string][]*apppb.Model
	resolved map[string]string
}

func (c syntheticCatalog) Models(context.Context) map[string][]*apppb.Model { return c.models }
func (c syntheticCatalog) ResolveModel(_, id string) string                 { return c.resolved[id] }

// An agent's own list names aliases while its requests name what each
// resolves to; both are offered, nothing else is, and an empty list says so.
func TestOffersAliasOrResolvedOnly(t *testing.T) {
	listed := syntheticCatalog{
		models:   map[string][]*apppb.Model{"synthetic": {{Id: ""}, {Id: "large"}, {Id: "small"}}},
		resolved: map[string]string{"": "synthetic-large-2", "large": "synthetic-large-2", "small": "synthetic-small-1"},
	}
	for _, c := range []struct {
		catalog syntheticCatalog
		engine  *bridge.Provider
		model   string
		refusal string
	}{
		{catalog: listed, model: "large"},
		{catalog: listed, model: "synthetic-large-2"},
		{catalog: listed, model: "synthetic-small-1"},
		{catalog: listed, model: "synthetic-other-3", refusal: "does not offer model synthetic-other-3"},
		{catalog: syntheticCatalog{}, model: "synthetic-large-2", refusal: "lists no models"},
		{catalog: listed, engine: &bridge.Provider{Models: []string{"endpoint-model"}}, model: "endpoint-model"},
		{catalog: listed, engine: &bridge.Provider{Models: []string{"endpoint-model"}}, model: "synthetic-large-2", refusal: "does not offer"},
		{catalog: listed, engine: &bridge.Provider{}, model: "endpoint-model", refusal: "does not offer"},
	} {
		err := Server{Catalog: c.catalog}.offers(context.Background(), "synthetic", c.engine, c.model)
		var rejection *state.Rejection
		switch {
		case c.refusal == "" && err != nil:
			t.Errorf("%s refused: %v", c.model, err)
		case c.refusal != "" && (!errors.As(err, &rejection) || rejection.Code != "forbidden" || !strings.Contains(rejection.Message, c.refusal)):
			t.Errorf("%s: want refusal %q, got %v", c.model, c.refusal, err)
		}
	}
}
