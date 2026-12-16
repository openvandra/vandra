package main

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/agentplugin"
	"github.com/Bowl42/vandra/internal/app/claude"
	"github.com/Bowl42/vandra/internal/app/codex"
)

func openExitPlugin(id string, personal bool) (agentplugin.Open, error) {
	switch id {
	case "claude":
		return func(ctx context.Context, init agentplugin.Init) (app.Agent, error) {
			agent, err := shipped[id](ctx, init)
			if err != nil {
				return nil, err
			}
			c := agent.(*claude.Agent)
			c.EngineOnly = true
			c.DiscardAfterTurn = personal
			if personal {
				sweepRAMLinks(c.Projects, c.Engine)
			}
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
			if personal {
				return agent, nil
			}
			return &exitCodex{Agent: agent}, nil
		}, nil
	}
	return nil, errors.New("exit plugins support claude and codex")
}
