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

// An agent's own sign-in offers exactly the concrete ids its models run
// as, which are the ones its requests name: an alias its own picker lists
// is refused like any other id, a long-context "[1m]" id only as itself,
// and an empty list says so.
func TestOffersListedIdsOnly(t *testing.T) {
	listed := syntheticCatalog{
		models: map[string][]*apppb.Model{"synthetic": {{Id: "", StandsFor: "Large", Resolved: "synthetic-large-2"}, {Id: "large", Name: "Large", Resolved: "synthetic-large-2"}, {Id: "synthetic-small-1"}}},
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

// A borrower sees an agent's own models by their concrete ids only: each
// alias row as the model it runs as, rows naming one model once, and the
// default's model even if no other row names it.
func TestExitListsConcreteIds(t *testing.T) {
	local := []*apppb.Model{
		{StandsFor: "synthetic-huge-3", Resolved: "synthetic-huge-3"},
		{Id: "large", Name: "Large", Resolved: "synthetic-large-2"},
		{Id: "large-latest", Name: "Large latest", Resolved: "synthetic-large-2"},
		{Id: "synthetic-small-1", Name: "Small"},
	}
	var got []string
	for _, m := range concrete(local) {
		got = append(got, m.GetId()+"="+m.GetName()+m.GetResolved())
	}
	if strings.Join(got, " ") != "= synthetic-large-2=Large synthetic-small-1=Small synthetic-huge-3=synthetic-huge-3" {
		t.Fatalf("offered %q", got)
	}
	if local[1].GetId() != "large" {
		t.Fatal("the agent's own list was changed")
	}
}
