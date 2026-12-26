package agyacp

import (
	"context"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/agentplugin"
)

// Open locates agy and prepares its plugin without running the program.
func Open(version string) agentplugin.Open {
	return func(ctx context.Context, init agentplugin.Init) (app.Agent, error) {
		path, err := init.Command("agy")
		if err != nil {
			return nil, err
		}
		return New(ctx, Config{Path: path, Dir: init.Dir, Version: version, AgyVersion: init.Version})
	}
}
