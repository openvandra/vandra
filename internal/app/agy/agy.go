// Package agy runs Google's Antigravity CLI as a Vandra agent, through
// its Agent Client Protocol server, "agy acp". Vandra says who it is to
// agy, reads only agy's settings to tell how it signs in, never its
// credentials or its conversation files, and has agy's own history
// replayed through the protocol.
package agy

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/acp"
	"github.com/Bowl42/vandra/internal/app/acpagent"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

const (
	modelOption  = "model"
	effortOption = "thought_level"
	// keptFile holds, in the plugin's directory, the models agy's
	// sessions last offered, for before a session offers them again.
	// Never its tier: that decides what the account permits, so only a
	// session of this run says it.
	keptFile = "agy.json"
)

// Config says how to run agy.
type Config struct {
	// Path is agy's program; empty looks for "agy".
	Path string
	// Dir is the plugin's own directory.
	Dir string
	// Version is Vandra's.
	Version string
	// Home is agy's settings directory; empty is its usual one.
	Home string
	// Env is agy's environment; nil is the plugin's.
	Env []string
}

// Agent is agy as an app.Agent.
type Agent struct {
	*acpagent.Agent
	dir      string
	settings string
	keySet   bool

	mu   sync.Mutex
	kept kept
	// tier is what the last session of this run said of agy's tier;
	// zero before one has, or when it said none.
	tier Tier
}

type kept struct {
	Models []*keptModel      `json:"models,omitempty"`
	Effort []acp.ConfigValue `json:"effort,omitempty"`
}

type keptModel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// The levels agy runs sessions at, each one of its modes by the same id.
var levels = []*apppb.PermissionLevel{
	{Id: "default", Label: "Default", Description: "Asks before edits and commands, as agy's settings say", Risk: apppb.PermissionRisk_PERMISSION_RISK_ASK},
	{Id: "accept-edits", Label: "Accept edits", Description: "Edits files in the workspace without asking", Risk: apppb.PermissionRisk_PERMISSION_RISK_AUTO_EDIT},
	{Id: "auto", Label: "Auto", Description: "Edits and runs safe commands without asking; asks before irreversible actions", Risk: apppb.PermissionRisk_PERMISSION_RISK_AUTO_EDIT},
	{Id: "plan", Label: "Plan", Description: "Plans before doing anything", Risk: apppb.PermissionRisk_PERMISSION_RISK_READ_ONLY},
}

// New starts agy, so that one that cannot run fails here.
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
	a := &Agent{dir: cfg.Dir, settings: filepath.Join(cfg.Home, "settings.json"), keySet: hasKey(env)}
	if b, err := os.ReadFile(filepath.Join(cfg.Dir, keptFile)); err == nil {
		_ = json.Unmarshal(b, &a.kept)
	}
	inner, err := acpagent.New(ctx, acpagent.Config{
		Name:    "Antigravity",
		Command: acp.Command{Path: cfg.Path, Args: []string{"acp"}, Dir: cfg.Dir, Env: cfg.Env},
		Dir:     cfg.Dir,
		Version: cfg.Version,
	})
	if err != nil {
		return nil, err
	}
	inner.Levels = levels
	inner.Modes = map[string]string{}
	for _, l := range levels {
		inner.Modes[l.GetId()] = l.GetId()
	}
	inner.ModelOption, inner.EffortOption = modelOption, effortOption
	inner.Setup = a.setup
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
func (a *Agent) setup(s acp.SessionSetup) {
	var meta struct {
		Antigravity struct {
			Tier json.RawMessage `json:"tier"`
		} `json:"antigravity"`
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	// A session that says no tier leaves it unknown, not as before: the
	// account may have changed since.
	a.tier = Tier{}
	if json.Unmarshal(s.Meta, &meta) == nil {
		var t Tier
		if json.Unmarshal(meta.Antigravity.Tier, &t) == nil && (t.ID != "" || t.Name != "") {
			a.tier = t
		}
	}
	for _, o := range s.ConfigOptions {
		switch o.ID {
		case modelOption:
			a.kept.Models = a.kept.Models[:0]
			for _, v := range o.Options {
				a.kept.Models = append(a.kept.Models, &keptModel{ID: v.Value, Name: v.Name})
			}
		case effortOption:
			a.kept.Effort = o.Options
		}
	}
	if b, err := json.Marshal(a.kept); err == nil {
		_ = os.WriteFile(filepath.Join(a.dir, keptFile), b, 0o600)
	}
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

// RestrictsUses: a Google account permits only a person's turns.
func (a *Agent) RestrictsUses() {}

// Models are agy's own default and the models its sessions last offered,
// each with the thinking levels they offered.
func (a *Agent) Models(context.Context) ([]*apppb.Model, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var efforts []*apppb.Effort
	for _, e := range a.kept.Effort {
		if e.Value != "" {
			efforts = append(efforts, &apppb.Effort{Id: e.Value, Name: e.Name, Description: e.Description})
		}
	}
	out := []*apppb.Model{{Name: "Default", Efforts: efforts}}
	for _, m := range a.kept.Models {
		out = append(out, &apppb.Model{Id: m.ID, Name: m.Name, Efforts: efforts})
	}
	return out, nil
}
