// Package agyacp runs Google's Antigravity CLI as a Vandra agent, through
// its Agent Client Protocol server, "agy acp". Vandra says who it is to
// agy, reads only agy's settings and documented status output to tell how it
// signs in, never its credentials or its conversation files. Recordings belong
// to this plugin.
package agyacp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acp"
	"github.com/openvandra/vandra/internal/app/acpagent"
	"github.com/openvandra/vandra/internal/app/agyplan"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
)

const (
	modelOption  = "model"
	effortOption = "thought_level"
	// keptFile holds, in the plugin's directory, the models agy's
	// sessions last offered, for before a session offers them again.
	// Never its tier: that decides what the account permits, so only a
	// session of this run says it.
	keptFile = "agy-acp.json"
	// accountKeptFile holds the cached models for one isolated account.
	accountKeptFile = "models.json"
	// defaultIdleReap is how long an added account's agy acp process stays
	// alive with no active or held turns before being closed.
	defaultIdleReap = 15 * time.Minute
)

var errAccountBusy = errors.New("agy-acp: account is busy")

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
	// Home is agy's settings directory for the default login; empty is its usual one.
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

// Agent is agy as an app.Agent. It explicitly routes every session method by
// SessionRef.Provider so an added account can never fall back to the default
// login runtime.
type Agent struct {
	cfg      Config
	dir      string
	realHome string
	baseEnv  []string

	defaultRT *accountRuntime

	now           func() time.Time
	idleAfter     time.Duration
	statusTimeout time.Duration
	signInTimeout time.Duration
	wrapOS        string

	// Test hooks for deterministic concurrency ordering without sleeps.
	onBeforeInit         func(id string)
	onBeforeDeleteRemove func(id string)
	onAfterTokenSwap     func(ctx context.Context, id string) error
	onBeforeIdleReap     func(id string)
	onAfterIdleReap      func(id string)
	onBeforeTurnACP      func(id string)
	onBeforePlanRead     func(id string)

	mu       sync.Mutex
	accounts map[string]*accountRuntime    // valid provider ID -> runtime
	signing  map[string]context.CancelFunc // provider IDs currently in AccountSignIn
	deleting map[string]bool               // provider IDs currently being deleted
	initWait map[string]chan struct{}      // runtime construction in progress
	signInWG sync.WaitGroup                // active AccountSignIn calls
	closed   bool
}

// Close the descriptor without LOCK_UN so an inherited descriptor keeps
// the same lock until the last short-lived command exits.
func releaseAccount(lock *os.File) {
	if lock != nil {
		_ = lock.Close()
	}
}

type accountRuntime struct {
	agent      *Agent
	id         string // "" for default login, valid provider ID for added account
	dir        string // plugin dir for "", accounts/<id> for added
	home       string // real home for "", accounts/<id>/home for added
	settings   string
	keySet     bool
	acp        *acpagent.Agent
	keptModels *acpagent.KeptModels
	plan       *agyplan.Reader

	discoverMu sync.Mutex
	discovery  *modelDiscovery
	waits      probeWaits

	mu        sync.Mutex
	tier      Tier
	email     string
	idleTimer *time.Timer
	idleGen   uint64
	idleHolds int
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

var (
	_ app.Agent              = (*Agent)(nil)
	_ app.Compactor          = (*Agent)(nil)
	_ app.PermissionChanger  = (*Agent)(nil)
	_ app.Metered            = (*Agent)(nil)
	_ app.Linewise           = (*Agent)(nil)
	_ app.SessionModelSource = (*Agent)(nil)
	_ app.Accounted          = (*Agent)(nil)
	_ app.Restricting        = (*Agent)(nil)
	_ app.PlanReader         = (*Agent)(nil)
	_ app.Resting            = (*Agent)(nil)
)

// New prepares the plugin without starting agy.
func New(ctx context.Context, cfg Config) (*Agent, error) {
	if cfg.Path == "" {
		cfg.Path = "agy"
	}
	realHome := envValue(cfg.Env, "HOME")
	if realHome == "" {
		var err error
		realHome, err = os.UserHomeDir()
		if err != nil {
			return nil, err
		}
	}
	if cfg.Home == "" {
		cfg.Home = filepath.Join(realHome, ".gemini", "antigravity-cli")
	}
	baseEnv := cfg.Env
	if baseEnv == nil {
		baseEnv = os.Environ()
	}
	a := &Agent{
		cfg:           cfg,
		dir:           cfg.Dir,
		realHome:      realHome,
		baseEnv:       baseEnv,
		now:           time.Now,
		idleAfter:     defaultIdleReap,
		statusTimeout: 10 * time.Second,
		signInTimeout: 15 * time.Minute,
		wrapOS:        runtime.GOOS,
		accounts:      map[string]*accountRuntime{},
		signing:       map[string]context.CancelFunc{},
		deleting:      map[string]bool{},
		initWait:      map[string]chan struct{}{},
	}
	def, err := a.newRuntime(ctx, "", cfg.Dir, realHome, cfg.Home, cfg.Env, cfg.Env, filepath.Join(cfg.Dir, keptFile), "", false)
	if err != nil {
		return nil, err
	}
	a.defaultRT = def
	a.recoverAllAccountTokens()
	return a, nil
}

func (a *Agent) newRuntime(ctx context.Context, id, rtDir, home, settingsDir string, acpEnv, planEnv []string, keptPath, holdKey string, idleReap bool, stagingLock ...*os.File) (*accountRuntime, error) {
	checkEnv := acpEnv
	if checkEnv == nil {
		checkEnv = os.Environ()
	}
	rt := &accountRuntime{
		agent:      a,
		id:         id,
		dir:        rtDir,
		home:       home,
		settings:   filepath.Join(settingsDir, "settings.json"),
		keySet:     id == "" && hasKey(checkEnv),
		keptModels: acpagent.NewProbedModels(keptPath, modelOption, effortOption, a.cfg.modelCacheVersion()),
	}
	rt.keptModels.SetResolver(ResolveModel)
	rt.plan = &agyplan.Reader{
		Path:    a.cfg.Path,
		Version: a.cfg.AgyVersion,
		Dir:     rtDir,
		Env:     planEnv,
		Skip:    func() bool { return rt.Kind() == KindAPIKey },
	}
	holds, holder := a.cfg.Holds, a.cfg.Holder
	if id == "staging" {
		holds, holder = "", nil
	}
	inner, err := acpagent.New(ctx, acpagent.Config{
		Name:          "Antigravity",
		Lazy:          true,
		Command:       acp.Command{Path: a.cfg.Path, Args: []string{"acp"}, Dir: rtDir, Env: acpEnv},
		Dir:           rtDir,
		TranscriptDir: a.dir,
		HoldKey:       holdKey,
		AccountID:     id,
		AllowProvider: id != "",
		Version:       a.cfg.Version,
		Holds:         holds,
		Holder:        holder,
		ExtraFiles:    stagingLock,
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
	inner.CheckResumedModel = true
	inner.Setup = rt.setup
	inner.Config = rt.keptModels.KeepConfig
	inner.DefaultModel = rt.keptModels.DefaultModel
	inner.DefaultEffort = rt.keptModels.DefaultEffort
	inner.KeepDefaultEffort = rt.keptModels.KeepDefaultEffort
	inner.Used = func(u acp.PromptUsage) {
		rt.plan.Spent(u.InputTokens, u.OutputTokens, u.ThoughtTokens, u.CachedReadTokens)
	}
	inner.ResolveModel = ResolveModel
	inner.Started = func(ctx context.Context, out app.Output) error {
		account, restrictions, err := rt.accountInfo()
		if err != nil {
			return err
		}
		return out.Account(account, restrictions)
	}
	if idleReap {
		inner.OnIdle = rt.scheduleIdleReap
	}
	rt.acp = inner
	return rt, nil
}

// hasKey says the environment sets GEMINI_API_KEY, without keeping it.
func hasKey(env []string) bool {
	return envValue(env, "GEMINI_API_KEY") != ""
}

// envValue returns the last value set for key in env, or empty if unset.
func envValue(env []string, key string) string {
	v, _ := envLookup(env, key)
	return v
}

// envLookup returns the last value set for key in env and whether key was present.
func envLookup(env []string, key string) (string, bool) {
	prefix := key + "="
	val := ""
	found := false
	for _, kv := range env {
		if len(kv) >= len(prefix) && kv[:len(prefix)] == prefix {
			val = kv[len(prefix):]
			found = true
		}
	}
	return val, found
}

func accountIDOf(p *app.Provider) (string, error) {
	if p == nil {
		return "", nil
	}
	if p.Kind != apppb.ProviderKind_PROVIDER_KIND_AGENT_ACCOUNT {
		return "", fmt.Errorf("agy-acp: unsupported provider kind %s", p.Kind)
	}
	if !uri.ValidID(p.ID) {
		return "", errors.New("agy-acp: invalid account id")
	}
	return p.ID, nil
}

func (a *Agent) holdKey(id string) string {
	if id == "" {
		return ""
	}
	return a.dir + "\x00" + id
}

// setup keeps what a session says of agy's tier and models.
func (rt *accountRuntime) setup(s acp.SessionSetup, fresh bool) {
	var meta struct {
		Antigravity struct {
			Tier json.RawMessage `json:"tier"`
		} `json:"antigravity"`
	}
	rt.mu.Lock()
	// A session that says no tier leaves it unknown, not as before: the
	// account may have changed since.
	rt.tier = Tier{}
	if json.Unmarshal(s.Meta, &meta) == nil {
		var t Tier
		if json.Unmarshal(meta.Antigravity.Tier, &t) == nil && (t.ID != "" || t.Name != "") {
			rt.tier = t
		}
	}
	rt.mu.Unlock()
	rt.keptModels.Keep(s, fresh)
}

func (rt *accountRuntime) cancelIdleReap() {
	rt.mu.Lock()
	rt.idleGen++
	if rt.idleTimer != nil {
		rt.idleTimer.Stop()
		rt.idleTimer = nil
	}
	rt.mu.Unlock()
}

// beginACP cancels any pending idle reap and marks an ACP operation active
// atomically under rt.mu so a firing idle timer cannot close the process
// before Turn, Compact, Reattach, or discovery enters rt.acp.
func (rt *accountRuntime) beginACP() func() {
	rt.mu.Lock()
	rt.idleGen++
	if rt.idleTimer != nil {
		rt.idleTimer.Stop()
		rt.idleTimer = nil
	}
	release := rt.acp.EnterActivity()
	rt.mu.Unlock()
	return release
}

// beginIdleHold suppresses idle reaping during non-ACP account operations
// (such as plan reads) without marking rt.acp.Busy() for sign-in or delete.
func (rt *accountRuntime) beginIdleHold() func() {
	if rt.id == "" {
		return func() {}
	}
	rt.mu.Lock()
	rt.idleGen++
	if rt.idleTimer != nil {
		rt.idleTimer.Stop()
		rt.idleTimer = nil
	}
	rt.idleHolds++
	rt.mu.Unlock()
	return func() {
		rt.mu.Lock()
		rt.idleHolds--
		reschedule := rt.idleHolds == 0 && !rt.acp.Busy() && rt.acp.Running()
		rt.mu.Unlock()
		if reschedule {
			rt.scheduleIdleReap()
		}
	}
}

func (rt *accountRuntime) scheduleIdleReap() {
	if rt.id == "" {
		return
	}
	wait := rt.agent.idleAfter
	if wait <= 0 {
		wait = defaultIdleReap
	}
	rt.mu.Lock()
	if rt.idleHolds > 0 || rt.acp.Busy() || !rt.acp.Running() {
		rt.mu.Unlock()
		return
	}
	rt.idleGen++
	gen := rt.idleGen
	if rt.idleTimer != nil {
		rt.idleTimer.Stop()
	}
	rt.idleTimer = time.AfterFunc(wait, func() {
		rt.reapIdle(gen)
	})
	rt.mu.Unlock()
}

func (rt *accountRuntime) reapIdle(gen uint64) {
	if hook := rt.agent.onBeforeIdleReap; hook != nil {
		hook(rt.id)
	}
	rt.agent.mu.Lock()
	closed := rt.agent.closed
	signing := rt.agent.signing[rt.id] != nil
	rt.mu.Lock()
	var closeFn func()
	if !closed && !signing && rt.idleGen == gen && rt.idleHolds == 0 {
		var ok bool
		closeFn, ok = rt.acp.DetachIdle()
		if ok {
			rt.idleTimer = nil
		}
	}
	rt.mu.Unlock()
	rt.agent.mu.Unlock()
	if closeFn != nil {
		closeFn()
	}
	if hook := rt.agent.onAfterIdleReap; hook != nil {
		hook(rt.id)
	}
}

// stopIfIdle closes an idle added-account ACP process immediately without
// waiting for idleAfter (used after cold model-discovery probes).
func (rt *accountRuntime) stopIfIdle() {
	if rt.id == "" {
		return
	}
	rt.agent.mu.Lock()
	closed := rt.agent.closed
	signing := rt.agent.signing[rt.id] != nil
	rt.mu.Lock()
	var closeFn func()
	if !closed && !signing && rt.idleHolds == 0 {
		var ok bool
		closeFn, ok = rt.acp.DetachIdle()
		if ok {
			rt.idleGen++
			if rt.idleTimer != nil {
				rt.idleTimer.Stop()
				rt.idleTimer = nil
			}
		}
	}
	rt.mu.Unlock()
	rt.agent.mu.Unlock()
	if closeFn != nil {
		closeFn()
	}
}

func (rt *accountRuntime) close() {
	rt.cancelIdleReap()
	rt.plan.Close()
	rt.acp.Close()
}

// Kind is how the default agy login signs in now, as far as Vandra can tell.
func (a *Agent) Kind() Kind { return a.defaultRT.Kind() }

func (rt *accountRuntime) Kind() Kind {
	s, readable := readSettings(rt.settings)
	rt.mu.Lock()
	tier := rt.tier
	rt.mu.Unlock()
	return classify(s, readable, rt.keySet, tier)
}

func (rt *accountRuntime) accountInfo() (*apppb.AgentAccount, *apppb.AgentRestrictions, error) {
	rt.mu.Lock()
	tier, email := rt.tier, rt.email
	rt.mu.Unlock()
	k := rt.Kind()
	return account(k, tier, email), Restrictions(k), nil
}

// Account is how the default agy login signs in, from its settings and the
// tier a session of this run last said, and the uses that permits; agy is not
// asked, as asking would open a session.
func (a *Agent) Account(context.Context) (*apppb.AgentAccount, *apppb.AgentRestrictions, error) {
	return a.defaultRT.accountInfo()
}

// Permissions are the permission levels agy runs sessions at.
func (a *Agent) Permissions() []*apppb.PermissionLevel { return a.defaultRT.acp.Permissions() }

// Project turns a transcript line into items.
func (a *Agent) Project(b []byte) ([]*apppb.Item, error) { return acpagent.ProjectLine(b) }

// Ledger lists all saved transcripts kept by this plugin.
func (a *Agent) Ledger(ctx context.Context) ([]app.LedgerFile, error) {
	return a.defaultRT.acp.Ledger(ctx)
}

// Meter reads what each turn used from its stop line.
func (a *Agent) Meter() app.Meter { return a.defaultRT.acp.Meter() }

// MetersLinewise marks that each stop line meters itself independently.
func (a *Agent) MetersLinewise() { a.defaultRT.acp.MetersLinewise() }

// Process returns the default login's ACP process, starting it if needed.
func (a *Agent) Process(ctx context.Context) (*acp.Process, error) {
	return a.defaultRT.acp.Process(ctx)
}

// Models returns the cached models for the default login.
func (a *Agent) Models(ctx context.Context) ([]*apppb.Model, error) {
	return a.defaultRT.keptModels.Models(ctx)
}

// AccountModels reads only the runtime that learned these models during
// a turn. A passive account probe would also run a sign-in check.
func (a *Agent) AccountModels(ctx context.Context, providerID string) ([]*apppb.Model, error) {
	a.mu.Lock()
	rt := a.accounts[providerID]
	busy := a.closed || a.deleting[providerID] || a.signing[providerID] != nil
	a.mu.Unlock()
	if busy || rt == nil {
		return nil, nil
	}
	return rt.keptModels.Models(ctx)
}

// SetPermission changes the permission level of a running turn on the
// session's chosen account.
func (a *Agent) SetPermission(ctx context.Context, s app.SessionRef) error {
	rt, err := a.existingRuntime(s.Provider)
	if err != nil {
		return err
	}
	if rt == nil {
		return errors.New("the session is not running a turn")
	}
	return rt.acp.SetPermission(ctx, s)
}

// StopResting ends all idle agy acp processes across the default and added
// accounts before an agent upgrade.
func (a *Agent) StopResting(context.Context) error {
	for _, rt := range a.allRuntimes() {
		rt.cancelIdleReap()
		rt.acp.StopIfIdle()
	}
	return nil
}

// Close cancels any active sign-ins, waits for them to clean up, and ends all
// plan reads and agy processes across every account.
func (a *Agent) Close() {
	cancels, list := a.beginShutdown()
	for _, cancel := range cancels {
		cancel()
	}
	a.signInWG.Wait()
	for _, rt := range list {
		rt.close()
	}
}

func (a *Agent) beginShutdown() (cancels []context.CancelFunc, list []*accountRuntime) {
	a.mu.Lock()
	a.closed = true
	for _, cancel := range a.signing {
		if cancel != nil {
			cancels = append(cancels, cancel)
		}
	}
	list = make([]*accountRuntime, 0, len(a.accounts)+1)
	list = append(list, a.defaultRT)
	for id, rt := range a.accounts {
		list = append(list, rt)
		delete(a.accounts, id)
	}
	a.mu.Unlock()
	return cancels, list
}

func (a *Agent) allRuntimes() []*accountRuntime {
	a.mu.Lock()
	defer a.mu.Unlock()
	list := make([]*accountRuntime, 0, len(a.accounts)+1)
	list = append(list, a.defaultRT)
	for _, rt := range a.accounts {
		list = append(list, rt)
	}
	return list
}

func (a *Agent) existingRuntime(p *app.Provider) (*accountRuntime, error) {
	id, err := accountIDOf(p)
	if err != nil {
		return nil, err
	}
	if id == "" {
		return a.defaultRT, nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.accounts[id], nil
}

// PlanLimits reads the plan of agy's default sign-in, which an API key has none of.
func (a *Agent) PlanLimits(ctx context.Context, afterTurn bool) ([]*apppb.LimitWindow, error) {
	return a.defaultRT.plan.PlanLimits(ctx, afterTurn)
}

// RestrictsUses declares the personal account limits on proxying and guests.
func (a *Agent) RestrictsUses() {}
