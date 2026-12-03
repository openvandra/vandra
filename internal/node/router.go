package node

import (
	"context"
	"fmt"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/router"
)

// RouterPlugin declares a stdio router command.
type RouterPlugin struct {
	ID   string
	Argv []string
}

func startRouters(ctx context.Context, a *app.App, cfg Config, exe string) error {
	if len(cfg.RouterPlugins) > 15 {
		return fmt.Errorf("node: too many routers")
	}
	a.Routers = map[string]*router.Plugin{}
	seen := map[string]bool{"manual": true}
	specs := append([]RouterPlugin{{ID: "sticky", Argv: []string{exe, "router-plugin", "sticky"}}}, cfg.RouterPlugins...)
	for _, spec := range specs {
		if seen[spec.ID] {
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
			continue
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
