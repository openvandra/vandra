package exit

import (
	"cmp"
	"context"
	"slices"

	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// concrete is an agent's own list as an Exit offers it: each model by the
// one id it runs as, which is what a borrower's requests name, as
// "claude-opus-5-5" for "opus". An alias means what it does only on the
// lending Node, so none is offered. The default's model is offered too,
// listed under no other row or not.
func concrete(list []*apppb.Model) []*apppb.Model {
	out := make([]*apppb.Model, 0, len(list)+1)
	var standsFor string
	var efforts []*apppb.Effort
	for _, m := range list {
		id := cmp.Or(m.GetResolved(), m.GetId())
		if m.GetId() == "" {
			standsFor, efforts = m.GetResolved(), m.GetEfforts()
			id = ""
		} else if slices.ContainsFunc(out, func(o *apppb.Model) bool { return o.GetId() == id }) {
			continue
		}
		m = proto.CloneOf(m)
		m.Id, m.Resolved = id, ""
		out = append(out, m)
	}
	if standsFor != "" && !slices.ContainsFunc(out, func(o *apppb.Model) bool { return o.GetId() == standsFor }) {
		out = append(out, &apppb.Model{Id: standsFor, Name: standsFor, Efforts: efforts})
	}
	return out
}

// offeredModels is each agent's own list as the Exit offers it.
func (h Server) offeredModels(ctx context.Context) map[string][]*apppb.Model {
	models := h.Catalog.Models(ctx)
	for agent, list := range models {
		models[agent] = concrete(list)
	}
	return models
}
