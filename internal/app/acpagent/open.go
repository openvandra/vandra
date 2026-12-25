package acpagent

import (
	"context"
	"errors"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acp"
	"github.com/openvandra/vandra/internal/app/agentplugin"
)

// Open makes, for a plugin, the agent that runs the program argv: any
// agent speaking ACP, added as a custom one, named name; the program the
// Node chose, if it chose one, stands for argv[0]. It runs in the
// plugin's directory with the plugin's environment.
func Open(name string, argv []string, version string) agentplugin.Open {
	return func(ctx context.Context, init agentplugin.Init) (app.Agent, error) {
		dir := init.Dir
		if len(argv) == 0 || argv[0] == "" {
			return nil, errors.New("acpagent: no program to run")
		}
		if init.Program != "" {
			cmd, err := init.Command(argv[0])
			if err != nil {
				return nil, err
			}
			argv = append([]string{cmd}, argv[1:]...)
		}
		return New(ctx, Config{
			Name:    name,
			Command: acp.Command{Path: argv[0], Args: argv[1:], Dir: dir},
			Dir:     dir,
			Version: version,
		})
	}
}
