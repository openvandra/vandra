package codex

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/apppb"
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
	{Id: "read-only", Label: "Read only", Description: "Reads without asking; asks before changing anything", Risk: apppb.PermissionRisk_PERMISSION_RISK_READ_ONLY},
	{Id: "workspace", Label: "Workspace", Description: "Edits within the session's folder without asking; asks to go further, and has no network", Risk: apppb.PermissionRisk_PERMISSION_RISK_AUTO_EDIT, Default: true},
	{Id: "full", Label: "Full access", Description: "Does anything, anywhere, without asking", Risk: apppb.PermissionRisk_PERMISSION_RISK_FULL},
}

func (*Agent) Permissions() []*apppb.PermissionLevel { return levels }

// levelOf is s's level id.
func levelOf(s app.SessionRef) string {
	if s.Permission == "" {
		return "workspace"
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

// openedThread is a Codex thread ready for a turn, compaction, or reattach.
type openedThread struct {
	id           string
	provider     string
	exclusive    bool
	needsBind    bool
	handoffFrom  string
	verifiedTurn string
}

// thread opens s's Codex thread for reattachment (following == true), where
// no binding change or provider handoff takes place.
func (a *Agent) thread(ctx context.Context, r *rpc, s app.SessionRef, out app.Output, following bool) (string, error) {
	th, err := a.openThread(ctx, r, s, out, following)
	if err != nil {
		return "", err
	}
	if err := bindThread(out, th); err != nil {
		if th.handoffFrom != "" {
			a.unloadQuietly(r, th.id)
		}
		return "", err
	}
	return th.id, nil
}

// openThread starts s's Codex thread, forks the one it copies, or resumes s's
// thread on this connection with s's provider. Before resuming or forking an
// existing thread, it verifies that thread's original provider against the
// requested provider (failing closed if unknown or different) so prior
// conversation history and old credentials are never sent to another provider.
// Cross-provider switches hand off to a fresh thread/start; cross-provider or
// unverified forks are refused. Callers bind the returned thread only after
// pre-start checks pass.
func (a *Agent) openThread(ctx context.Context, r *rpc, s app.SessionRef, out app.Output, following bool) (openedThread, error) {
	want := providerID(s.Provider)
	target := want
	if following {
		if s.Native != "" {
			a.mu.Lock()
			applied, loaded := a.loaded[s.Native]
			loaded = loaded && a.rpc == r
			a.mu.Unlock()
			if loaded {
				return openedThread{id: s.Native, provider: applied, exclusive: isVandraProvider(applied)}, nil
			}
		}
		if err := reportAccount(ctx, r, out); err != nil {
			return openedThread{}, err
		}
		params := threadPolicy(s)
		params["threadId"], params["excludeTurns"] = s.Native, true
		var t threadReply
		if err := r.call(ctx, "thread/resume", params, &t); err != nil {
			return openedThread{}, err
		}
		if err := t.check(s, true); err != nil {
			return openedThread{}, err
		}
		if s.Native != "" && t.Thread.ID != s.Native {
			return openedThread{}, fmt.Errorf("codex: resumed thread %q as %q", s.Native, t.Thread.ID)
		}
		switch {
		case t.Thread.Status.Type == "active":
			id, err := findActive(ctx, r, t.Thread.ID)
			if err != nil {
				return openedThread{}, err
			}
			if id == "" {
				return openedThread{}, fmt.Errorf("%w: active thread %q reported no in-progress turn", errBusy, t.Thread.ID)
			}
		case isInactiveStatus(t.Thread.Status.Type):
		default:
			return openedThread{}, fmt.Errorf("%w: cannot confirm status %q of resumed thread %q", errBusy, t.Thread.Status.Type, t.Thread.ID)
		}
		if t.Thread.Path != "" {
			a.remember(t.Thread.ID, t.Thread.Path)
		}
		a.mu.Lock()
		if a.rpc == r {
			a.loaded[t.Thread.ID] = t.ModelProvider
		}
		a.mu.Unlock()
		return openedThread{id: t.Thread.ID, provider: t.ModelProvider, exclusive: isVandraProvider(t.ModelProvider)}, nil
	}

	knownMismatch := false
	prevProvider := ""
	prevStatus := ""
	if s.Native != "" {
		a.mu.Lock()
		applied, loaded := a.loaded[s.Native]
		loaded = loaded && a.rpc == r
		a.mu.Unlock()
		if loaded {
			if target == "" {
				c, err := readConfig(ctx, r, s.Cwd)
				if err != nil {
					return openedThread{}, err
				}
				target = cmp.Or(c.Provider, "openai")
			}
			if fits(applied, target) {
				return openedThread{id: s.Native, provider: applied, exclusive: isVandraProvider(applied)}, nil
			}
			knownMismatch = true
			prevProvider = applied
		}
	}
	if err := reportAccount(ctx, r, out); err != nil {
		return openedThread{}, err
	}
	if target == "" && (s.Native != "" || s.ForkFrom != "") {
		c, err := readConfig(ctx, r, s.Cwd)
		if err != nil {
			return openedThread{}, err
		}
		target = cmp.Or(c.Provider, "openai")
	}

	if s.Native != "" && !knownMismatch {
		prev, status, err := a.inspectThread(ctx, r, s.Native)
		if err != nil {
			if p, ok := needsProviderHandoff(err, target); ok {
				knownMismatch = true
				prevProvider = p
			} else {
				return openedThread{}, err
			}
		} else if !fits(prev, target) {
			// Unknown or different original provider: fail closed by handing off
			// to a fresh thread rather than calling thread/resume with a new
			// provider, which older Codex versions silently accept in-place.
			knownMismatch = true
			prevProvider = prev
			prevStatus = status
		}
	}
	if knownMismatch {
		if err := a.prepareHandoff(ctx, r, s.Native, prevProvider, prevStatus); err != nil {
			return openedThread{}, err
		}
	}

	if s.Native == "" && s.ForkFrom != "" {
		a.mu.Lock()
		forkProvider, loaded := a.loaded[s.ForkFrom]
		loaded = loaded && a.rpc == r
		a.mu.Unlock()
		if !loaded {
			var err error
			forkProvider, _, err = a.inspectThread(ctx, r, s.ForkFrom)
			if err != nil {
				return openedThread{}, err
			}
		}
		if !fits(forkProvider, target) {
			if forkProvider == "" {
				return openedThread{}, fmt.Errorf("codex: cannot verify model provider of thread %q before forking", s.ForkFrom)
			}
			return openedThread{}, fmt.Errorf("codex: cannot fork thread %q from provider %q to %q", s.ForkFrom, forkProvider, target)
		}
	}

	params := threadPolicy(s)
	withProvider(params, s.Provider)
	method := "thread/start"
	switch {
	case s.Native != "" && !knownMismatch:
		method = "thread/resume"
		params["threadId"], params["excludeTurns"] = s.Native, true
	case s.ForkFrom != "" && !knownMismatch:
		method = "thread/fork"
		params["threadId"], params["excludeTurns"] = s.ForkFrom, true
		if s.ForkAt != "" {
			turn, err := a.turnOf(s.ForkFrom, s.ForkAt)
			if err != nil {
				return openedThread{}, err
			}
			params["lastTurnId"] = turn
		}
	}
	if method == "thread/start" && len(s.Tools) > 0 {
		params["dynamicTools"] = dynamicTools(s.Tools)
	}
	if want == "" && method != "thread/start" {
		// Named, or Codex takes the provider the thread last ran with,
		// which may be one Vandra defined for it alone.
		params["modelProvider"] = target
	}
	var t threadReply
	handoff := knownMismatch
	startFresh := func() error {
		// Fresh thread/start carries only the new provider's configuration and
		// never sends the previous thread's rollout history or credentials.
		fresh := threadPolicy(s)
		withProvider(fresh, s.Provider)
		if len(s.Tools) > 0 {
			fresh["dynamicTools"] = dynamicTools(s.Tools)
		}
		t = threadReply{}
		method = "thread/start"
		handoff = true
		return r.call(ctx, method, fresh, &t)
	}
	if err := r.call(ctx, method, params, &t); err != nil {
		if method == "thread/resume" {
			if prev, ok := needsProviderHandoff(err, target); ok {
				if herr := a.prepareHandoff(ctx, r, s.Native, prev, ""); herr != nil {
					return openedThread{}, herr
				}
				if serr := startFresh(); serr != nil {
					return openedThread{}, serr
				}
				err = nil
			}
		}
		if err != nil {
			return openedThread{}, err
		}
	}
	if method == "thread/resume" && t.Thread.ID != s.Native {
		return openedThread{}, fmt.Errorf("codex: resumed thread %q as %q", s.Native, t.Thread.ID)
	}
	if method == "thread/resume" && !fits(t.ModelProvider, target) {
		// Codex kept the previous provider on the thread. Never unload and
		// retry thread/resume (older Codex silently switches in-place and sends
		// old history to the new provider). Verify active ownership first, then
		// unload and hand off to a fresh thread on the requested provider.
		switch {
		case isInactiveStatus(t.Thread.Status.Type):
		case t.Thread.Status.Type == "active":
			if !strings.HasPrefix(t.ModelProvider, providerPrefix) {
				return openedThread{}, fmt.Errorf("codex: the thread runs with provider %q: another client may have it open", t.ModelProvider)
			}
			turn, err := findActive(ctx, r, s.Native)
			if err != nil {
				return openedThread{}, err
			}
			if turn == "" {
				return openedThread{}, fmt.Errorf("%w: another client may have it open", errBusy)
			}
			if err := settleTurn(ctx, r, s.Native, turn); err != nil {
				return openedThread{}, err
			}
		default:
			return openedThread{}, fmt.Errorf("codex: cannot confirm status %q of thread %q before handoff", t.Thread.Status.Type, s.Native)
		}
		if err := a.unload(ctx, r, s.Native); err != nil {
			return openedThread{}, err
		}
		if err := startFresh(); err != nil {
			return openedThread{}, err
		}
	}
	if !fits(t.ModelProvider, target) {
		if t.Thread.ID != "" && t.Thread.ID != s.Native {
			a.unloadQuietly(r, t.Thread.ID)
		}
		return openedThread{}, fmt.Errorf("codex: the thread runs with provider %q: another client may have it open", t.ModelProvider)
	}
	if err := t.check(s, method == "thread/resume"); err != nil {
		if handoff && t.Thread.ID != "" && t.Thread.ID != s.Native {
			a.unloadQuietly(r, t.Thread.ID)
		}
		return openedThread{}, err
	}
	if handoff {
		if t.Thread.ID == s.Native {
			return openedThread{}, fmt.Errorf("codex: provider handoff reused thread %q", s.Native)
		}
	} else if s.Native != "" && t.Thread.ID != s.Native {
		return openedThread{}, fmt.Errorf("codex: resumed thread %q as %q", s.Native, t.Thread.ID)
	}
	if t.Thread.Path != "" {
		a.remember(t.Thread.ID, t.Thread.Path)
	}
	var verifiedTurn string
	switch {
	case t.Thread.Status.Type == "active":
		// Still running a turn; only record it for settling if this session
		// owns it (never interrupt another client's non-Vandra turn).
		var err error
		verifiedTurn, err = a.findActiveForSession(ctx, r, s, t.Thread.ID, t.ModelProvider)
		if err != nil {
			return openedThread{}, err
		}
	case method == "thread/resume" && !isInactiveStatus(t.Thread.Status.Type):
		return openedThread{}, fmt.Errorf("%w: cannot confirm status %q of resumed thread %q", errBusy, t.Thread.Status.Type, t.Thread.ID)
	}
	a.mu.Lock()
	if a.rpc == r {
		a.loaded[t.Thread.ID] = t.ModelProvider
	}
	a.mu.Unlock()
	res := openedThread{
		id:           t.Thread.ID,
		provider:     t.ModelProvider,
		exclusive:    isVandraProvider(t.ModelProvider) || method == "thread/start",
		needsBind:    s.Native == "" || handoff,
		verifiedTurn: verifiedTurn,
	}
	if handoff {
		res.handoffFrom = s.Native
	}
	return res, nil
}

func bindThread(out app.Output, th openedThread) error {
	if !th.needsBind {
		return nil
	}
	if th.handoffFrom != "" {
		if hb, ok := out.(app.HandoffBinder); ok {
			return hb.BindHandoff(th.id)
		}
	}
	return out.Bind(th.id)
}

func rollbackThread(out app.Output, previous string) error {
	if previous == "" {
		return nil
	}
	if hb, ok := out.(app.HandoffBinder); ok {
		return hb.RollbackHandoff(previous)
	}
	return out.Bind(previous)
}

// unload lets thread go from this connection, so that resuming it again
// applies a provider; Codex keeps a loaded thread's otherwise. It uses the
// reserved cleanup call pool so saturated normal calls cannot block cleanup.
func (a *Agent) unload(ctx context.Context, r *rpc, thread string) error {
	a.mu.Lock()
	if a.rpc == r {
		delete(a.loaded, thread)
	}
	a.mu.Unlock()
	return r.callCleanup(ctx, "thread/unsubscribe", map[string]any{"threadId": thread}, nil)
}

const unloadTimeout = 2 * time.Second

func (a *Agent) unloadWithTimeout(r *rpc, thread string) error {
	ctx, cancel := context.WithTimeout(context.Background(), unloadTimeout)
	defer cancel()
	return a.unload(ctx, r, thread)
}

func (a *Agent) unloadQuietly(r *rpc, thread string) {
	_ = a.unloadWithTimeout(r, thread)
}

// rollbackAndUnload rolls back a fresh handoff binding and unloads the
// abandoned thread, surfacing any rollback or unload failure via errors.Join
// while preserving errors.Is/As against cause.
func (a *Agent) rollbackAndUnload(r *rpc, out app.Output, th openedThread, cause error) error {
	rerr := rollbackThread(out, th.handoffFrom)
	uerr := a.unloadWithTimeout(r, th.id)
	errs := []error{cause}
	if rerr != nil {
		errs = append(errs, fmt.Errorf("codex: rollback handoff: %w", rerr))
	}
	if uerr != nil {
		errs = append(errs, fmt.Errorf("codex: unload handoff thread %q: %w", th.id, uerr))
	}
	if len(errs) == 1 {
		return cause
	}
	return errors.Join(errs...)
}

// savedProvider reads model_provider from threadID's unique, identity-verified
// rollout session_meta record, or returns "" when the rollout is absent,
// ambiguous, lacks a matching id, or does not record a provider.
func (a *Agent) savedProvider(threadID string) string {
	_, meta, ok := a.resolveUniqueRollout(threadID)
	if !ok {
		return ""
	}
	return meta.Provider
}

// inspectThread determines threadID's original modelProvider without resuming
// it, consulting the rollout session_meta first and falling back to read-only
// thread/read when local metadata is unavailable.
func (a *Agent) inspectThread(ctx context.Context, r *rpc, threadID string) (provider, status string, err error) {
	if saved := a.savedProvider(threadID); saved != "" {
		return saved, "", nil
	}
	var read struct {
		Thread struct {
			ID            string `json:"id"`
			Path          string `json:"path"`
			ModelProvider string `json:"modelProvider"`
			Status        struct {
				Type string `json:"type"`
			} `json:"status"`
		} `json:"thread"`
	}
	if err := r.call(ctx, "thread/read", map[string]any{"threadId": threadID}, &read); err != nil {
		return "", "", err
	}
	if read.Thread.ID == "" || read.Thread.ID != threadID {
		return "", "", fmt.Errorf("codex: thread/read returned thread %q for %q", read.Thread.ID, threadID)
	}
	if read.Thread.Path != "" {
		a.remember(threadID, read.Thread.Path)
	}
	return read.Thread.ModelProvider, read.Thread.Status.Type, nil
}

// prepareHandoff ensures an existing thread on prevProvider can safely be left
// behind before starting a fresh thread on another provider. Active turns on a
// non-Vandra (or unknown/conflicting) provider may belong to another client
// and are never interrupted; active turns on a verified Vandra provider are
// settled before unloading.
func (a *Agent) prepareHandoff(ctx context.Context, r *rpc, threadID, prevProvider, knownStatus string) error {
	status := knownStatus
	liveProvider := prevProvider
	if status == "" {
		var read struct {
			Thread struct {
				ID            string `json:"id"`
				ModelProvider string `json:"modelProvider"`
				Status        struct {
					Type string `json:"type"`
				} `json:"status"`
			} `json:"thread"`
		}
		err := r.call(ctx, "thread/read", map[string]any{"threadId": threadID}, &read)
		switch {
		case err == nil:
			if read.Thread.ID == "" || read.Thread.ID != threadID {
				return fmt.Errorf("codex: thread/read returned thread %q for %q", read.Thread.ID, threadID)
			}
			status = read.Thread.Status.Type
			liveProvider = read.Thread.ModelProvider
		case isThreadNotFound(err, threadID):
			status = "notLoaded"
			liveProvider = ""
		default:
			return err
		}
	}
	switch {
	case isInactiveStatus(status):
	case status == "active":
		if prevProvider != "" && liveProvider != prevProvider {
			return fmt.Errorf("codex: thread %q reports provider %q (expected %q): another client may have it open", threadID, liveProvider, prevProvider)
		}
		if !strings.HasPrefix(liveProvider, providerPrefix) {
			return fmt.Errorf("codex: the thread runs with provider %q: another client may have it open", liveProvider)
		}
		turn, err := findActive(ctx, r, threadID)
		if err != nil {
			return err
		}
		if turn == "" {
			return fmt.Errorf("%w: another client may have it open", errBusy)
		}
		if err := settleTurn(ctx, r, threadID, turn); err != nil {
			return err
		}
	default:
		return fmt.Errorf("codex: cannot confirm status %q of thread %q before handoff", status, threadID)
	}
	a.mu.Lock()
	_, ok := a.loaded[threadID]
	wasLoaded := a.rpc == r && ok
	a.mu.Unlock()
	if wasLoaded {
		if err := a.unload(ctx, r, threadID); err != nil {
			return err
		}
	}
	return nil
}
