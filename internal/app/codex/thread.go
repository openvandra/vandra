package codex

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// level is how Codex runs at one of Vandra's permission levels.
type level struct {
	approval string // approvalPolicy
	sandbox  string // thread/start's sandbox mode
	// turn is turn/start's sandboxPolicy, which Codex keeps for later
	// turns too.
	turn map[string]any
}

// Without network or writable roots beyond the session's directory.
var workspaceSandbox = map[string]any{
	"type":                "workspaceWrite",
	"writableRoots":       []string{},
	"networkAccess":       false,
	"excludeTmpdirEnvVar": true,
	"excludeSlashTmp":     true,
}

var codexLevels = map[string]level{
	"workspace": {approval: "on-request", sandbox: "workspace-write", turn: workspaceSandbox},
	"read-only": {approval: "on-request", sandbox: "read-only", turn: map[string]any{"type": "readOnly", "networkAccess": false}},
	"full":      {approval: "never", sandbox: "danger-full-access", turn: map[string]any{"type": "dangerFullAccess"}},
}

var levels = []*apppb.PermissionLevel{
	{Id: "workspace", Label: "Workspace", Description: "Edits within the session's folder without asking; asks to go further, and has no network", Risk: apppb.PermissionRisk_PERMISSION_RISK_AUTO_EDIT},
	{Id: "read-only", Label: "Read only", Description: "Reads without asking; asks before changing anything", Risk: apppb.PermissionRisk_PERMISSION_RISK_READ_ONLY},
	{Id: "full", Label: "Full access", Description: "Does anything, anywhere, without asking", Risk: apppb.PermissionRisk_PERMISSION_RISK_FULL},
}

func (*Agent) Permissions() []*apppb.PermissionLevel { return levels }

// levelOf is s's level id.
func levelOf(s app.SessionRef) string {
	if s.Permission == "" {
		return levels[0].GetId()
	}
	return s.Permission
}

// threadPolicy asks for s's level explicitly, so that settings cannot
// choose another.
func threadPolicy(s app.SessionRef) map[string]any {
	l := codexLevels[levelOf(s)]
	return map[string]any{
		"cwd":               s.Cwd,
		"approvalPolicy":    l.approval,
		"approvalsReviewer": "user",
		"sandbox":           l.sandbox,
		"config": map[string]any{"sandbox_workspace_write": map[string]any{
			"network_access":         false,
			"writable_roots":         []string{},
			"exclude_tmpdir_env_var": true,
			"exclude_slash_tmp":      true,
		}},
	}
}

type threadReply struct {
	Thread struct {
		ID     string `json:"id"`
		Path   string `json:"path"`
		Status struct {
			Type string `json:"type"`
		} `json:"status"`
	} `json:"thread"`
	Cwd           string `json:"cwd"`
	ModelProvider string `json:"modelProvider"`
	// Raw, since these take shapes other than Vandra's levels, such as
	// granular approval or a network policy, which must not fail decoding.
	ApprovalPolicy json.RawMessage `json:"approvalPolicy"`
	Sandbox        struct {
		Type          string          `json:"type"`
		WritableRoots []string        `json:"writableRoots"`
		NetworkAccess json.RawMessage `json:"networkAccess"`
	} `json:"sandbox"`
}

// level names the level t's policy is, or "" if it is none of them.
func (t threadReply) level() string {
	s, approval := t.Sandbox, string(t.ApprovalPolicy)
	offline := string(s.NetworkAccess) == "false"
	switch {
	case approval == `"on-request"` && s.Type == "workspaceWrite" && offline && len(s.WritableRoots) == 0:
		return "workspace"
	case approval == `"on-request"` && s.Type == "readOnly" && offline:
		return "read-only"
	case approval == `"never"` && s.Type == "dangerFullAccess":
		return "full"
	}
	return ""
}

// check verifies the thread app-server started, forked or resumed for s. A
// new thread must have s's level. A resumed one may still have the level
// an earlier turn left it at, since Codex keeps a running thread's policy
// rather than taking the one asked for; the next turn sets s's level, but
// the thread must be at one of Vandra's.
func (t threadReply) check(s app.SessionRef, resumed bool) error {
	got := t.level()
	if t.Thread.ID == "" || t.Cwd != s.Cwd || got == "" || !resumed && got != levelOf(s) {
		return fmt.Errorf("%w: cwd %q, approval %s, sandbox %s %s", errPolicy, t.Cwd, t.ApprovalPolicy, t.Sandbox.Type, t.Sandbox.NetworkAccess)
	}
	return nil
}

// thread starts s's Codex thread, or forks the one it copies, binding the
// new thread to the session before using it; or it resumes s's thread on
// this connection, with s's provider. When following an existing turn, it
// keeps that thread and its provider. It returns the thread's id.
func (a *Agent) thread(ctx context.Context, r *rpc, s app.SessionRef, out app.Output, following bool) (string, error) {
	want := providerID(s.Provider)
	if s.Native != "" {
		a.mu.Lock()
		applied, loaded := a.loaded[s.Native]
		loaded = loaded && a.rpc == r
		a.mu.Unlock()
		if loaded && (following || fits(applied, want)) {
			return s.Native, nil
		}
		if loaded {
			if err := a.unload(ctx, r, s.Native); err != nil {
				return "", err
			}
		}
	}
	if err := reportAccount(ctx, r, out); err != nil {
		return "", err
	}
	params := threadPolicy(s)
	if !following {
		withProvider(params, s.Provider)
	}
	method := "thread/start"
	switch {
	case s.Native != "":
		method = "thread/resume"
		params["threadId"], params["excludeTurns"] = s.Native, true
	case s.ForkFrom != "":
		method = "thread/fork"
		params["threadId"], params["excludeTurns"] = s.ForkFrom, true
		if s.ForkAt != "" {
			turn, err := a.turnOf(s.ForkFrom, s.ForkAt)
			if err != nil {
				return "", err
			}
			params["lastTurnId"] = turn
		}
	}
	if method == "thread/start" && len(s.Tools) > 0 {
		params["dynamicTools"] = dynamicTools(s.Tools)
	}
	if !following && want == "" && method != "thread/start" {
		// Named, or Codex takes the provider the thread last ran with,
		// which may be one Vandra defined for it alone.
		c, err := readConfig(ctx, r, s.Cwd)
		if err != nil {
			return "", err
		}
		params["modelProvider"] = cmp.Or(c.Provider, "openai")
	}
	var t threadReply
	if err := r.call(ctx, method, params, &t); err != nil {
		return "", err
	}
	if !following && method == "thread/resume" && !fits(t.ModelProvider, want) {
		// Loaded since before, as a connection that has gone left it, it
		// kept the provider it had: let it go and resume it again.
		if err := a.unload(ctx, r, s.Native); err != nil {
			return "", err
		}
		if err := r.call(ctx, method, params, &t); err != nil {
			return "", err
		}
		if !fits(t.ModelProvider, want) {
			// Only a provider defined by Vandra identifies a running turn
			// as ours to interrupt. Another client may own any other turn.
			if t.Thread.Status.Type == "active" {
				if !strings.HasPrefix(t.ModelProvider, providerPrefix) {
					return "", fmt.Errorf("codex: the thread runs with provider %q: another client may have it open", t.ModelProvider)
				}
				if err := findActive(ctx, r, s.Native); err != nil {
					return "", err
				}
				if err := settle(ctx, r, s.Native); err != nil {
					return "", err
				}
			}
			// Codex may keep a thread loaded, with its provider, though no
			// client holds it: go on in a fork of it, which takes s's. The
			// fork's transcript runs on from the thread's.
			if err := a.unload(ctx, r, s.Native); err != nil {
				return "", err
			}
			method = "thread/fork"
			if err := r.call(ctx, method, params, &t); err != nil {
				return "", err
			}
		}
	}
	if !following && !fits(t.ModelProvider, want) {
		return "", fmt.Errorf("codex: the thread runs with provider %q: another client may have it open", t.ModelProvider)
	}
	if err := t.check(s, method == "thread/resume"); err != nil {
		return "", err
	}
	if s.Native == "" || method == "thread/fork" {
		if err := out.Bind(t.Thread.ID); err != nil {
			return "", err
		}
	} else if t.Thread.ID != s.Native {
		return "", fmt.Errorf("codex: resumed thread %q as %q", s.Native, t.Thread.ID)
	}
	if t.Thread.Path != "" {
		a.remember(t.Thread.ID, t.Thread.Path)
	}
	if t.Thread.Status.Type == "active" {
		// Still running a turn, from a connection that has gone.
		if err := findActive(ctx, r, t.Thread.ID); err != nil {
			return "", err
		}
	}
	a.mu.Lock()
	if a.rpc == r {
		a.loaded[t.Thread.ID] = t.ModelProvider
	}
	a.mu.Unlock()
	return t.Thread.ID, nil
}

// unload lets thread go from this connection, so that resuming it again
// applies a provider; Codex keeps a loaded thread's otherwise.
func (a *Agent) unload(ctx context.Context, r *rpc, thread string) error {
	a.mu.Lock()
	if a.rpc == r {
		delete(a.loaded, thread)
	}
	a.mu.Unlock()
	return r.call(ctx, "thread/unsubscribe", map[string]any{"threadId": thread}, nil)
}
