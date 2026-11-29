package claude

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

const probeTTL = time.Minute

type probeResult struct {
	models    []*apppb.Model
	commands  []*apppb.Command
	account   *apppb.AgentAccount
	signedOut bool
	until     time.Time
	// installed is the program it ran, which an upgrade replaces.
	installed string
}

// probe shares one throwaway process between account, model and command
// discovery.
func (a *Agent) probe(ctx context.Context) (*probeResult, error) {
	a.probeMu.Lock()
	defer a.probeMu.Unlock()
	installed := a.Installed()
	if a.probed != nil && time.Now().Before(a.probed.until) && a.probed.installed == installed {
		return a.probed, nil
	}
	dir, err := os.MkdirTemp("", "vandra-claude-models-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	holds, err := a.holds()
	if err != nil {
		return nil, err
	}
	p, err := start(ctx, a.Holder, filepath.Join(holds, "probe-"+newID()[:8]), a.Command, []string{
		"--print", "--verbose",
		"--input-format", "stream-json", "--output-format", "stream-json",
		"--no-session-persistence",
	}, childEnv(os.Environ()), dir, nil, false)
	if err != nil {
		return nil, err
	}
	defer p.close()
	models, err := a.models(ctx, p)
	if err != nil {
		return nil, err
	}
	a.probed = &probeResult{models: models, commands: p.currentCommands(), account: p.account, signedOut: signedOut(p.init), until: time.Now().Add(probeTTL), installed: installed}
	return a.probed, nil
}

// Installed names Claude Code's program as installed now.
func (a *Agent) Installed() string { return app.ProgramStamp(a.Command) }
