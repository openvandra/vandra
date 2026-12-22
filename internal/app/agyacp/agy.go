// Package agyacp runs Google's Antigravity CLI as a Vandra agent, through
// its Agent Client Protocol server, "agy acp". Vandra says who it is to
// agy, reads only agy's settings to tell how it signs in, never its
// credentials or its conversation files. Recordings belong to this plugin.
package agyacp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/acp"
	"github.com/Bowl42/vandra/internal/app/acpagent"
	"github.com/Bowl42/vandra/internal/app/agyplan"
	"github.com/Bowl42/vandra/internal/apppb"
)

const (
	modelOption  = "model"
	effortOption = "thought_level"
	// keptFile holds, in the plugin's directory, the models agy's
	// sessions last offered, for before a session offers them again.
	// Never its tier: that decides what the account permits, so only a
	// session of this run says it.
	keptFile = "agy-acp.json"
)

// Config says how to run agy.
type Config struct {
	// Path is agy's program; empty looks for "agy".
	Path string
	// Dir is the plugin's own directory.
	Dir string
	// Version is Vandra's.
	Version string
	// AgyVersion is agy's, as the Node found it; empty if unknown.
	AgyVersion string
	// Home is agy's settings directory; empty is its usual one.
	Home string
	// Env is agy's environment; nil is the plugin's.
	Env []string
	// Holds is the directory of Unix sockets this agent's holder and MCP
	// endpoints serve on; empty uses a temporary directory. Unused on Windows.
	Holds string
	// Holder runs a detached holder process; empty runs the holder within
	// this process. Unused on Windows.
	Holder []string
}

// Agent is agy as an app.Agent.
type Agent struct {
	dir string
	*acpagent.Agent
	*acpagent.KeptModels
	settings string
	keySet   bool
	plan     *agyplan.Reader

	discoverMu sync.Mutex
	// waits and now are held by discoverMu.
	waits      probeWaits
	now        func() time.Time
	agyVersion string
	mu         sync.Mutex
	// tier is what the last session of this run said of agy's tier;
	// zero before one has, or when it said none.
	tier Tier
}

// The levels agy runs sessions at, each one of its modes by the same id,
// from least risky to most risky. Accept edits comes before auto so auto
// (which also runs safe commands) is the last of equal risk and chosen
// for auto-edit and Dangerous.
var levels = []*apppb.PermissionLevel{
	{Id: "plan", Label: "Plan", Description: "Plans before doing anything", Risk: apppb.PermissionRisk_PERMISSION_RISK_READ_ONLY},
	{Id: "default", Label: "Default", Description: "Asks before edits and commands, as agy's settings say", Risk: apppb.PermissionRisk_PERMISSION_RISK_ASK, Default: true},
	{Id: "accept-edits", Label: "Accept edits", Description: "Edits files in the workspace without asking", Risk: apppb.PermissionRisk_PERMISSION_RISK_AUTO_EDIT},
	{Id: "auto", Label: "Auto", Description: "Edits without asking and runs safe commands when Auto is available", Risk: apppb.PermissionRisk_PERMISSION_RISK_AUTO_EDIT},
}

// New prepares the plugin without starting agy.
func New(ctx context.Context, cfg Config) (*Agent, error) {
	if cfg.Path == "" {
		cfg.Path = "agy"
	}
	if cfg.Home == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		cfg.Home = filepath.Join(home, ".gemini", "antigravity-cli")
	}
	env := cfg.Env
	if env == nil {
		env = os.Environ()
	}
	a := &Agent{
		dir:        cfg.Dir,
		KeptModels: acpagent.NewProbedModels(filepath.Join(cfg.Dir, keptFile), modelOption, effortOption, cfg.AgyVersion),
		settings:   filepath.Join(cfg.Home, "settings.json"),
		keySet:     hasKey(env),
		now:        time.Now,
		agyVersion: cfg.AgyVersion,
	}
	a.plan = &agyplan.Reader{Path: cfg.Path, Version: cfg.AgyVersion, Dir: cfg.Dir, Env: cfg.Env,
		Skip: func() bool { return a.Kind() == KindAPIKey }}
	inner, err := acpagent.New(ctx, acpagent.Config{
		Name:    "Antigravity",
		Lazy:    true,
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
	// Auto requires a terminal sandbox and is not offered on every host.
	// The Node still decides each command approval in Dangerous.
	inner.ModeFallback = map[string]string{"auto": "accept-edits"}
	inner.ModelOption, inner.EffortOption = modelOption, effortOption
	inner.Setup = a.setup
	inner.Config = a.KeepConfig
	inner.DefaultModel = a.KeptModels.DefaultModel
	inner.DefaultEffort = a.KeptModels.DefaultEffort
	inner.KeepDefaultEffort = a.KeptModels.KeepDefaultEffort
	inner.Used = func(u acp.PromptUsage) {
		a.plan.Spent(u.InputTokens, u.OutputTokens, u.ThoughtTokens, u.CachedReadTokens)
	}
	inner.Started = func(ctx context.Context, out app.Output) error {
		account, restrictions, err := a.Account(ctx)
		if err != nil {
			return err
		}
		return out.Account(account, restrictions)
	}
	a.Agent = inner
	return a, nil
}

// hasKey says the environment sets GEMINI_API_KEY, without keeping it.
func hasKey(env []string) bool {
	for _, kv := range env {
		if len(kv) > len("GEMINI_API_KEY=") && kv[:len("GEMINI_API_KEY=")] == "GEMINI_API_KEY=" {
			return true
		}
	}
	return false
}

// setup keeps what a session says of agy's tier and models.
func (a *Agent) setup(s acp.SessionSetup, fresh bool) {
	var meta struct {
		Antigravity struct {
			Tier json.RawMessage `json:"tier"`
		} `json:"antigravity"`
	}
	a.mu.Lock()
	// A session that says no tier leaves it unknown, not as before: the
	// account may have changed since.
	a.tier = Tier{}
	if json.Unmarshal(s.Meta, &meta) == nil {
		var t Tier
		if json.Unmarshal(meta.Antigravity.Tier, &t) == nil && (t.ID != "" || t.Name != "") {
			a.tier = t
		}
	}
	a.mu.Unlock()
	a.Keep(s, fresh)
}

// Kind is how agy signs in now, as far as Vandra can tell.
func (a *Agent) Kind() Kind {
	s, readable := readSettings(a.settings)
	a.mu.Lock()
	tier := a.tier
	a.mu.Unlock()
	return classify(s, readable, a.keySet, tier)
}

// Account is how agy signs in, from its settings and the tier a session
// of this run last said, and the uses that permits; agy is not asked, as asking would open
// a session.
func (a *Agent) Account(context.Context) (*apppb.AgentAccount, *apppb.AgentRestrictions, error) {
	a.mu.Lock()
	tier := a.tier
	a.mu.Unlock()
	k := a.Kind()
	return account(k, tier), Restrictions(k), nil
}

var _ app.PlanReader = (*Agent)(nil)

// Close ends a plan read under way with agy's sessions.
func (a *Agent) Close() {
	a.plan.Close()
	a.Agent.Close()
}

// PlanLimits reads the plan of agy's sign-in, which an API key has none of.
func (a *Agent) PlanLimits(ctx context.Context, afterTurn bool) ([]*apppb.LimitWindow, error) {
	return a.plan.PlanLimits(ctx, afterTurn)
}

// RestrictsUses declares the personal account limits on proxying and guests.
func (a *Agent) RestrictsUses() {}
