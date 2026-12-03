package exit

import (
	"context"
	"slices"
	"strings"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// engineLister answers "bridges.engines": this Node's agents that answer
// bridges, each with its models and the providers it can answer with. The
// Network's other Nodes, which may bridge to them, may list them too.
type Lister struct{ Server Server }

func (q Lister) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	if proto.Unmarshal(args, &apppb.ListEngines{}) != nil {
		return nil, &state.Rejection{Code: "invalid", Message: "malformed query"}
	}
	return proto.Marshal(q.Server.List(ctx))
}

func (h Server) List(ctx context.Context) *apppb.Engines {
	stored := h.Providers.Stored(ctx)
	slices.SortFunc(stored, func(x, y *apppb.Provider) int {
		return strings.Compare(x.GetName()+"\x00"+x.GetId(), y.GetName()+"\x00"+y.GetId())
	})
	models := h.Catalog.Models()
	out := &apppb.Engines{}
	for _, o := range h.Engines.Offered() {
		if h.Engines.Engine(o.ID) == nil {
			continue
		}
		allowed, own := h.Grants.AnswersBridges(ctx, o.ID)
		if !allowed {
			continue
		}
		e := &apppb.Engine{Agent: o.ID, Name: o.Name, Catalog: models[o.ID]}
		if own {
			e.Models = models[o.ID]
		}
		for _, p := range stored {
			if with, err := h.Providers.With(o.ID, p); err == nil {
				e.Providers = append(e.Providers, &apppb.EngineProvider{Id: p.GetId(), Name: p.GetName(), Kind: p.GetKind(), Models: with.Models})
			}
		}
		if len(e.Models) > 0 || len(e.Providers) > 0 {
			out.Engines = append(out.Engines, e)
		}
	}
	return out
}
