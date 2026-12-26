package claude

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

const probeTTL = time.Minute
const probePrefix = "vandra-claude-models-"

func (a *Agent) probeDir() (string, error) {
	if !a.EngineOnly {
		return os.MkdirTemp("", probePrefix)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	root, err := engineRoot(a.Engine)
	if err != nil {
		return "", err
	}
	// A probe may precede the first run. Sweep before creating its live directory.
	a.sweepEngine(root)
	return os.MkdirTemp(root, probePrefix)
}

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
	dir, err := a.probeDir()
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	holds, err := a.holds()
	if err != nil {
		return nil, err
	}
	args := []string{
		"--print", "--verbose",
		"--input-format", "stream-json", "--output-format", "stream-json",
		"--no-session-persistence",
	}
	env := childEnv(os.Environ())
	holder := a.Holder
	if a.EngineOnly {
		vars := map[string]string{}
		quietSettings(vars)
		settings, _ := json.Marshal(map[string]any{"disableAllHooks": true, "autoMemoryEnabled": false, "env": vars})
		args = append(args, "--tools", "", "--strict-mcp-config", "--safe-mode", "--setting-sources", "", "--disable-slash-commands", "--settings", string(settings))
		env = engineEnv(settingsEnv(env), dir)
		holder = nil
	}
	p, err := start(ctx, holder, filepath.Join(holds, "probe-"+newID()[:8]), a.Command, args, env, dir, nil, a.EngineOnly)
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
