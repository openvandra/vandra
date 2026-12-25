package omp

import (
	"context"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/agentplugin"
)

// Open makes, for a plugin, omp run from the program the Node chose, or
// else from path, empty for "omp" on the search path.
func Open(path, version string) agentplugin.Open {
	return func(ctx context.Context, init agentplugin.Init) (app.Agent, error) {
		if init.Program != "" {
			cmd, err := init.Command("omp")
			if err != nil {
				return nil, err
			}
			path = cmd
		}
		return New(ctx, Config{Path: path, Dir: init.Dir, Version: version})
	}
}
