package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/codex"
	"github.com/openvandra/vandra/internal/apppb"
)

func exitCodexHome() (string, error) {
	home := os.Getenv("CODEX_HOME")
	return home, checkExitCodexHome(home)
}

func checkExitCodexHome(home string) error {
	if !filepath.IsAbs(home) {
		return errors.New("standalone Codex requires an explicit, absolute CODEX_HOME dedicated to this Exit; sign in with vandra exit signin codex")
	}
	personal, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if filepath.Clean(home) == filepath.Join(personal, ".codex") {
		return errors.New("standalone Codex requires a dedicated CODEX_HOME separate from the personal ~/.codex directory; sign in with vandra exit signin codex")
	}
	for _, name := range []string{"AGENTS.md", "AGENTS.override.md"} {
		path := filepath.Join(home, name)
		_, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("checking standalone Codex home %s: %w", path, err)
		}
		return fmt.Errorf("%s: standalone Codex refused because the Exit would expose this instruction file", path)
	}
	return nil
}

// Codex rereads its authentication home's instructions on each request,
// including a continuation of an existing bridged conversation.
type exitCodex struct{ *codex.Agent }

func (a *exitCodex) Serve(ctx context.Context, caller app.BridgeCaller, p *app.Provider, turn *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error {
	if err := checkExitCodexHome(a.Home); err != nil {
		return fmt.Errorf("standalone Codex unavailable")
	}
	return a.Agent.Serve(ctx, caller, p, turn, send)
}
