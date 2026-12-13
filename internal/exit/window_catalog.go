package exit

import (
	"context"
	"slices"

	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/bridge"
)

func catalogModel(models []*apppb.Model, id string) bool {
	return slices.ContainsFunc(models, func(m *apppb.Model) bool { return m.GetId() == id || m.GetResolved() == id })
}

func (h Server) windowAllowed(ctx context.Context, agent string, p *bridge.Provider, model string) bool {
	if model == "" {
		return true
	}
	if p != nil {
		return slices.Contains(p.Models, model)
	}
	return h.Catalog != nil && catalogModel(h.Catalog.Models(ctx)[agent], model)
}

// Defer pruning until the matching provider has advertised its catalog.
func (w *Windows) listed(e *apppb.Engine) []*apppb.EngineWindow {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []*apppb.EngineWindow
	changed := false
	for k, n := range w.m {
		if k.agent != e.Agent {
			continue
		}
		known, valid := len(e.Catalog) > 0, catalogModel(e.Catalog, k.model)
		if k.provider != "" {
			i := slices.IndexFunc(e.Providers, func(p *apppb.EngineProvider) bool { return p.Id == k.provider })
			if i < 0 {
				continue
			}
			models := e.Providers[i].Models
			if len(models) > 0 {
				known, valid = true, slices.Contains(models, k.model)
			}
		}
		if k.model != "" && !valid {
			if known {
				delete(w.m, k)
				changed = true
			}
			continue
		}
		out = append(out, &apppb.EngineWindow{Provider: k.provider, Model: k.model, Window: n})
	}
	if changed {
		w.save()
	}
	return out
}
