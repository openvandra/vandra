package main

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/agentplugin"
	"github.com/openvandra/vandra/internal/app/claude"
	"github.com/openvandra/vandra/internal/app/codex"
)

func openExitPlugin(id string, personal bool, vault string) (agentplugin.Open, error) {
	switch id {
	case "claude":
		return func(ctx context.Context, init agentplugin.Init) (app.Agent, error) {
			init.Vault = vault
			agent, err := shipped[id](ctx, init)
			if err != nil {
				return nil, err
			}
			agent.(*claude.Agent).EngineOnly = true
			agent.(*claude.Agent).LegacyIDs = init.LegacyIDs
			return agent, nil
		}, nil
	case "codex":
		return func(_ context.Context, init agentplugin.Init) (app.Agent, error) {
			if !personal {
				if _, err := exitCodexHome(); err != nil {
					return nil, err
				}
			}
			command, err := init.Command("codex")
			if err != nil {
				return nil, err
			}
			agent, err := codex.New(command)
			if err != nil {
				return nil, err
			}
			agent.Private = true
			agent.EngineOnly = true
			agent.EngineState = filepath.Join(init.Dir, "engine")
			if vault != "" {
				if err := agent.PinExitStorage(); err != nil {
					return nil, err
				}
			}
			if personal {
				return agent, nil
			}
			return &exitCodex{Agent: agent}, nil
		}, nil
	}
	return nil, errors.New("exit plugins support claude and codex")
}
