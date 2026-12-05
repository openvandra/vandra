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

// An agent's own sign-in offers exactly the ids it lists, which are the
// ones its requests name: an alias it does not list is refused like any
// other id, a long-context "[1m]" id only as itself, and an empty list says so.
func TestOffersListedIdsOnly(t *testing.T) {
	listed := syntheticCatalog{
		models: map[string][]*apppb.Model{"synthetic": {{Id: "", StandsFor: "Large"}, {Id: "synthetic-large-2", Name: "Large"}, {Id: "synthetic-small-1"}}},
	}
	// The long context is its own id, as picked and as the turn names it.
	long := syntheticCatalog{models: map[string][]*apppb.Model{"synthetic": {{Id: "synthetic-large-2[1m]"}}}}
	for _, c := range []struct {
		catalog syntheticCatalog
		engine  *bridge.Provider
		model   string
		refusal string
	}{
		{catalog: listed, model: "synthetic-large-2"},
		{catalog: listed, model: "large", refusal: "does not offer model large"},
		{catalog: listed, model: "synthetic-small-1"},
		{catalog: listed, model: "synthetic-other-3", refusal: "does not offer model synthetic-other-3"},
		{catalog: listed, model: "synthetic-large-2[1m]", refusal: "does not offer model synthetic-large-2[1m]"},
		{catalog: long, model: "synthetic-large-2[1m]"},
		{catalog: long, model: "synthetic-large-2", refusal: "does not offer model synthetic-large-2"},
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
