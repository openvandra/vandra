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
	models map[string][]*apppb.Model
}

func (c syntheticCatalog) Models(context.Context) map[string][]*apppb.Model { return c.models }

// An agent's own sign-in offers exactly the names its own picker lists,
// as picked: an alias as itself, a long-context "[1m]" name only as
// itself, the id an alias resolves to here not at all, and an empty list
// says so.
func TestOffersListedNamesOnly(t *testing.T) {
	listed := syntheticCatalog{
		models: map[string][]*apppb.Model{"synthetic": {{Id: "", StandsFor: "Large", Resolved: "synthetic-large-2"}, {Id: "large", Name: "Large", Resolved: "synthetic-large-2"}, {Id: "small", Name: "Small", Resolved: "synthetic-small-1"}, {Id: "synthetic-old-1"}}},
	}
	long := syntheticCatalog{models: map[string][]*apppb.Model{"synthetic": {{Id: "large[1m]", Resolved: "synthetic-large-2[1m]"}}}}
	for _, c := range []struct {
		catalog syntheticCatalog
		engine  *bridge.Provider
		model   string
		refusal string
	}{
		{catalog: listed, model: "large"},
		{catalog: listed, model: "small"},
		{catalog: listed, model: "synthetic-old-1"},
		{catalog: listed, model: "synthetic-large-2", refusal: "does not offer model synthetic-large-2"},
		{catalog: listed, model: "huge", refusal: "does not offer model huge"},
		{catalog: listed, model: "large[1m]", refusal: "does not offer model large[1m]"},
		{catalog: long, model: "large[1m]"},
		{catalog: long, model: "large", refusal: "does not offer model large"},
		{catalog: syntheticCatalog{}, model: "large", refusal: "lists no models"},
		{catalog: listed, engine: &bridge.Provider{Models: []string{"endpoint-model"}}, model: "endpoint-model"},
		{catalog: listed, engine: &bridge.Provider{Models: []string{"endpoint-model"}}, model: "large", refusal: "does not offer"},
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
