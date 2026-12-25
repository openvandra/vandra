package exit

import (
	"context"
	"slices"
	"strings"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// Lister answers "bridge.engines": this Node's agents that answer
// bridges, each with its models and the providers it can answer with. The
// Network's other Nodes, which may bridge to them, may list them too.
type Lister struct{ Server Server }

func (q Lister) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if proto.Unmarshal(args, &apppb.ListEngines{}) != nil {
		return nil, &state.Rejection{Code: "invalid", Message: "malformed query"}
	}
	if peer.Role == keywire.RoleGuest {
		if err := q.Server.Grants.Peer(peer); err != nil {
			return nil, err
		}
	}
	out := q.Server.List(ctx)
	if peer.Role == keywire.RoleGuest {
		for _, e := range out.Engines {
			if q.Server.Grants.Open(peer, &apppb.EngineOpen{Agent: e.Agent}) != nil {
				e.Models = nil
				e.Own = false
			}
			e.Providers = slices.DeleteFunc(e.Providers, func(p *apppb.EngineProvider) bool {
				return q.Server.Grants.Open(peer, &apppb.EngineOpen{Agent: e.Agent, Provider: p.Id}) != nil
			})
			// Account display names can include the lender's email.
			for _, p := range e.Providers {
				if p.Kind == apppb.ProviderKind_PROVIDER_KIND_ACCOUNT {
					p.Name = "Account"
				}
			}
			if !e.Own && len(e.Providers) == 0 {
				e.Catalog = nil
			}
			// Only the windows of what is lent.
			e.Windows = slices.DeleteFunc(e.Windows, func(w *apppb.EngineWindow) bool {
				if w.Provider == "" {
					return !e.Own
				}
				return !slices.ContainsFunc(e.Providers, func(p *apppb.EngineProvider) bool { return p.Id == w.Provider })
			})
		}
		out.Engines = slices.DeleteFunc(out.Engines, func(e *apppb.Engine) bool { return !e.Own && len(e.Providers) == 0 })
		// Who borrows sees the plans of what it borrows, as a Node of the
		// Network sees them in its mirrors.
		out.ReportsLimits = true
		out.Limits = q.Server.lentLimits(ctx, out)
	}
	return proto.Marshal(out)
}

func (h Server) List(ctx context.Context) *apppb.Engines {
	stored := h.Providers.Stored(ctx)
	slices.SortFunc(stored, func(x, y *apppb.Provider) int {
		return strings.Compare(x.GetName()+"\x00"+x.GetId(), y.GetName()+"\x00"+y.GetId())
	})
	models := h.Catalog.Models(ctx)
	out := &apppb.Engines{}
	for _, o := range h.Engines.Offered() {
		if h.Engines.Engine(o.ID) == nil {
			continue
		}
		allowed, own := h.Grants.AnswersBridges(ctx, o.ID)
		if !allowed {
			continue
		}
		e := &apppb.Engine{Protection: o.Protection, Agent: o.ID, Name: o.Name, Own: own, Catalog: models[o.ID], BridgeGlobalInstructions: o.GlobalInstructions, PlaintextFallback: o.PlaintextFallback}
		if own {
			e.Models = models[o.ID]
		}
		for _, p := range stored {
			if with, err := h.Providers.With(o.ID, p); err == nil {
				e.Providers = append(e.Providers, &apppb.EngineProvider{Id: p.GetId(), Name: p.GetName(), Kind: p.GetKind(), Models: with.Models})
			}
		}
		e.Windows = h.Windows.listed(e)
		if own || len(e.Providers) > 0 {
			out.Engines = append(out.Engines, e)
		}
	}
	return out
}
