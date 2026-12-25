// Package omp runs Oh My Pi as a Vandra agent, through its Agent Client
// Protocol server, "omp acp".
package omp

import (
	"context"
	"path/filepath"

	"github.com/openvandra/vandra/internal/app/acp"
	"github.com/openvandra/vandra/internal/app/acpagent"
	"github.com/openvandra/vandra/internal/apppb"
)

const (
	modelOption  = "model"
	effortOption = "thought_level"
	// keptFile holds, in the plugin's directory, the models and thinking
	// levels omp's sessions last offered, for before a session offers
	// them again.
	keptFile = "omp.json"
)

// Config says how to run omp.
type Config struct {
	// Path is omp's program; empty looks for "omp".
	Path string
	// Dir is the plugin's own directory.
	Dir string
	// Version is Vandra's.
	Version string
	// Env is omp's environment; nil is the plugin's.
	Env []string
	// Holds is the directory of Unix sockets this agent's holder and MCP
	// endpoints serve on; empty uses a temporary directory. Unused on Windows.
	Holds string
	// Holder runs a detached holder process; empty runs the holder within
	// this process. Unused on Windows.
	Holder []string
}

// Agent is omp as an app.Agent.
type Agent struct {
	*acpagent.Agent
	*acpagent.KeptModels
}

// The levels omp runs sessions at, each one of its ACP modes by the same id.
// omp's "plan" mode is not offered while the ACP client does not support
// elicitation.form: without it, omp auto-approves proposed plans and exits
// plan mode without asking. Default is full: omp edits without asking, and
// its own settings (tools.approvalMode) can let commands run unasked too,
// which no ACP mode overrides.
var levels = []*apppb.PermissionLevel{
	{Id: "default", Label: "Default", Description: "Edits files without asking; commands as omp's settings allow", Risk: apppb.PermissionRisk_PERMISSION_RISK_FULL},
}

// New starts omp, so that one that cannot run fails here.
func New(ctx context.Context, cfg Config) (*Agent, error) {
	if cfg.Path == "" {
		cfg.Path = "omp"
	}
	kept := acpagent.NewKeptModels(filepath.Join(cfg.Dir, keptFile), modelOption, effortOption)
	kept.SetResolver(ResolveModel)
	inner, err := acpagent.New(ctx, acpagent.Config{
		Name:    "Oh My Pi",
		Command: acp.Command{Path: cfg.Path, Args: []string{"acp"}, Dir: cfg.Dir, Env: cfg.Env},
		Dir:     cfg.Dir,
		Version: cfg.Version,
		Holds:   cfg.Holds,
		Holder:  cfg.Holder,
	})
	if err != nil {
		return nil, err
	}
	inner.Levels = levels
	inner.Modes = map[string]string{}
	for _, l := range levels {
		inner.Modes[l.GetId()] = l.GetId()
	}
	inner.ModelOption = modelOption
	inner.EffortOption = effortOption
	inner.Setup = kept.Keep
	inner.Config = kept.KeepConfig
	inner.DefaultModel = kept.DefaultModel
	inner.DefaultEffort = kept.DefaultEffort
	inner.KeepDefaultEffort = kept.KeepDefaultEffort
	inner.ResolveModel = ResolveModel
	return &Agent{Agent: inner, KeptModels: kept}, nil
}
