package node

import (
	"context"
	"fmt"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/router"
)

// RouterPlugin declares a stdio router command.
type RouterPlugin struct {
	ID   string
	Argv []string
}

func startRouters(ctx context.Context, a *app.App, cfg Config) error {
	if len(cfg.RouterPlugins) > 15 {
		return fmt.Errorf("node: too many routers")
	}
	a.Routers = map[string]router.Router{}
	// The shipped routers run in the Node, as plugin instances.
	seen := map[string]bool{"manual": true}
	specs := cfg.RouterPlugins
	for _, spec := range specs {
		if seen[spec.ID] || a.HasShippedRouter(spec.ID) {
			return fmt.Errorf("node: duplicate router %q", spec.ID)
		}
		if !router.ValidID(spec.ID) || len(spec.Argv) == 0 {
			return fmt.Errorf("node: invalid router command %q", spec.ID)
		}
		seen[spec.ID] = true
	}
	for _, spec := range specs {
		p, err := router.Start(ctx, spec.ID, spec.Argv)
		if err != nil {
			cfg.Log.Error("router unavailable", "router", spec.ID, "err", err)
		}
		a.Routers[spec.ID] = p
	}
	return nil
}
func closeRouters(a *app.App) {
	for _, p := range a.Routers {
		p.Close()
	}
}
