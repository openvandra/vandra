package plugin

import (
	"context"
	"encoding/json"

	"github.com/openvandra/vandra/internal/app/internal/registrar"
)

// Listed is a grant as a person reads it: whether a revoke it does not
// supersede holds on this Node.
type Listed struct {
	Grant
	Revoked bool
}

// GrantsOf answers the grants of instance's active generation.
func (g *Grants) GrantsOf(ctx context.Context, instance string) ([]Listed, error) {
	in, err := loadInstance(ctx, g.Registrar, instance)
	if err != nil || in.Removed {
		return nil, err
	}
	entries, err := g.Registrar.List(ctx, registrar.GrantPrefix(instance, in.Generation.String()))
	if err != nil {
		return nil, err
	}
	out := make([]Listed, 0, len(entries))
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, e := range entries {
		var gr Grant
		if err := json.Unmarshal(e.Value, &gr); err != nil {
			return nil, err
		}
		if gr.Instance != instance || gr.Generation != in.Generation || gr.key() != e.Key {
			continue
		}
		out = append(out, Listed{Grant: gr, Revoked: g.revoked(gr)})
	}
	return out, nil
}

// DisabledHere reports whether in's generation was disabled on this Node.
func (g *Grants) DisabledHere(in Instance) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.disabledHere(in)
}
