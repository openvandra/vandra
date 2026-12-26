package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/agentplugin"
	"github.com/openvandra/vandra/internal/app/claude"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
	"github.com/openvandra/vandra/internal/exit"
)

type exitAgentStatus struct {
	Agent, State string
	account      string
	Allowed, Own bool
	// NoModels says its own sign-in lists no models, so that no guest can
	// name one.
	NoModels bool `json:",omitempty"`
	// PlaintextFallback says it runs without the Exit's protected
	// storage: borrowed turns may persist in plaintext.
	PlaintextFallback bool `json:",omitempty"`
	// StoragePending says its storage is not checked yet: its plugin is
	// starting or restarting.
	StoragePending bool `json:",omitempty"`
}
type exitProvider struct {
	Agent    string
	Provider bridge.Provider
}
type exitEngines struct {
	legacyDir       string
	plugins         map[string]*agentplugin.Plugin
	cli             map[string]*exitCLI
	providers       []exitProvider
	providerSources map[string]string
	homeSources     map[string]string
	claudeTokenHash string
	mu              sync.Mutex
	models          map[string][]*apppb.Model
	// storage is each agent's storage as last checked: "fallback",
	// "pending", or absent when protected.
	storage        map[string]string
	states         map[string]exitAgentStatus
	nodeHosted     bool
	ram            *ramDisk
	lock           *os.File
	vaultID, ramID []byte
	policy         map[string]exit.LendingPolicy
	database       *exit.Database
	// windows are the context windows of the models its agents answered.
	windows exit.Windows
	// answers are the answers given, kept as a requester's link drops.
	answers exit.Answers
	// catalogBy is when its agents' models are expected listed: a turn
	// arriving before waits for them, and a probe failing is retried
	// often until then.
	catalogBy time.Time
}

// exitCatalogWait is how long after it starts an Exit's catalog may still
// be read: a native probe can take seconds, more on a machine busy with
// the runs a restart just ended.
const exitCatalogWait = 45 * time.Second

// exitCatalogRetry is how often, until catalogBy, a model probe that
// failed is tried again.
const exitCatalogRetry = 2 * time.Second

func openExitEngines(ctx context.Context, dir, providers string, personal bool, signIn app.NativeSignIn, codexHome, ramDir string, legacy bool) (*exitEngines, error) {
	e := &exitEngines{nodeHosted: personal, plugins: map[string]*agentplugin.Plugin{}, cli: map[string]*exitCLI{}, models: map[string][]*apppb.Model{}, states: map[string]exitAgentStatus{}}
	var err error
	e.providers, err = loadExitProviders(providers)
	if err != nil {
		return nil, err
	}

	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if status := swapStatus(); status == "unknown" || status == "unencrypted" {
		slog.Warn("Exit swap protection unverified")
	}
	var legacyIDs []string
	pluginDir, vault := dir, ""
	e.ram, e.lock = exitStorage(dir, ramDir)
	if e.ram != nil && !personal {
		if err := dedicateClaudeSessions(e.ram.Path); err != nil {
			e.ram.Close()
			e.ram = nil
		}
	}
	if e.ram != nil {
		pluginDir = e.ram.Path
		vault = filepath.Join(dir, "vault", "claude")
		e.vaultID = bridge.RootID(vault)
		e.ramID = bridge.RootID(pluginDir)
		if legacy {
			e.legacyDir = dir
			legacyIDs = claude.PrepareLegacy(dir, time.Now())
		}
	} else {
		slog.Warn("Exit storage unavailable, plaintext may persist")
	}
	for _, id := range []string{"claude", "codex"} {
		e.states[id] = exitAgentStatus{Agent: id, State: "not installed"}
		program, err := exec.LookPath(id)
		if err != nil {
			continue
		}
		extra := signIn.Env(id)
		if id == "claude" && !personal {
			e.claudeTokenHash = setupTokenDigest(extra)
		}
		if id == "codex" && !personal {
			if err := checkExitCodexHome(codexHome); err != nil {
				e.states[id] = exitAgentStatus{Agent: id, State: "unavailable"}
				slog.Warn("Standalone Codex unavailable")
				continue
			}
			extra = []string{"CODEX_HOME=" + codexHome}
		}
		mode := "exit"
		if personal {
			mode = "exit-personal"
		}
		if e.ram != nil {
			if err := os.MkdirAll(filepath.Join(pluginDir, "agents", id, "engine"), 0700); err != nil {
				e.close()
				return nil, err
			}
		}
		var eligible []string
		if id == "claude" {
			eligible = legacyIDs
		}
		// A version read while the file changed belongs to neither.
		before, _ := identify(program)
		version := exitCLIVersion(ctx, program, id)
		if after, ok := identify(program); !ok || !before.same(after) {
			version = ""
		}
		e.cli[id] = newExitCLI(program, version, func(ctx context.Context, program string) string { return exitCLIVersion(ctx, program, id) })
		p, err := startPlugin(ctx, id, []string{exe, pluginCommand, mode, id, vault}, pluginDir, agentplugin.Init{LegacyIDs: eligible, Program: program, Version: version, Exit: true, ExtraEnv: extra})
		if err != nil {
			slog.Warn("Exit agent unavailable", "agent", id)
			continue
		}
		if !p.Declares(reflect.TypeFor[app.Engine]()) {
			p.Close()
			continue
		}
		for _, entry := range e.providers {
			if entry.Agent == id && ((entry.Provider.Kind == apppb.ProviderKind_PROVIDER_KIND_ACCOUNT && !p.ClaudeAccount()) || (entry.Provider.Kind != apppb.ProviderKind_PROVIDER_KIND_ACCOUNT && !slices.Contains(p.ProviderDialects(), entry.Provider.Dialect))) {
				p.Close()
				e.close()
				return nil, fmt.Errorf("%s cannot use provider dialect %s", id, entry.Provider.Dialect)
			}
		}
		e.plugins[id] = p
	}
	e.database, err = exit.OpenDatabase(filepath.Join(dir, "exit.db"))
	if err != nil {
		e.close()
		return nil, err
	}
	if err = e.replaceProviders(e.providers); err != nil {
		e.close()
		return nil, err
	}
	if err = e.windows.Keep(e.database); err != nil {
		e.close()
		return nil, err
	}
	e.refresh(ctx)
	// The wait counts from when it serves, its first probes done.
	e.catalogBy = time.Now().Add(exitCatalogWait)
	return e, nil
}
func (e *exitEngines) close() {
	if e.database != nil {
		_ = e.database.Close()
	}
	for _, p := range e.plugins {
		p.Close()
	}
	e.ram.Close()
	if e.lock != nil {
		_ = e.lock.Close()
	}
}

// probeModels lists id's models, unless already listed: a probe that failed or found none is tried again.
func (e *exitEngines) probeModels(ctx context.Context, id string, p *agentplugin.Plugin) {
	e.mu.Lock()
	listed := len(e.models[id]) > 0
	e.mu.Unlock()
	if listed || !p.Declares(reflect.TypeFor[app.Modeled]()) {
		return
	}
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	models, err := p.Models(probe)
	cancel()
	if err != nil {
		slog.Warn("Exit agent lists no models", "agent", id)
		return
	}
	e.mu.Lock()
	e.models[id] = models
	e.mu.Unlock()
}

func (e *exitEngines) refresh(ctx context.Context) {
	e.refreshStorage()
	for id, p := range e.plugins {
		e.probeModels(ctx, id, p)
		probe, cancel := context.WithTimeout(ctx, 4*time.Second)
		account, restrictions, err := p.Account(probe)
		cancel()
		e.refreshAccount(id, account, restrictions, err)
	}
}
func (e *exitEngines) refreshLoop(ctx context.Context) {
	expiry := time.NewTicker(time.Hour)
	defer expiry.Stop()
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	relist := time.NewTicker(exitCatalogRetry)
	defer relist.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-relist.C:
			if !now.Before(e.catalogBy) {
				relist.Stop()
				continue
			}
			for id, p := range e.plugins {
				e.probeModels(ctx, id, p)
			}
		case now := <-expiry.C:
			if e.legacyDir != "" {
				claude.SweepLegacy(e.legacyDir, now)
			}
		case <-tick.C:
			e.refresh(ctx)
		}
	}
}
func (e *exitEngines) status(ctx context.Context) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	rows := []exitAgentStatus{e.states["claude"], e.states["codex"]}
	for i := range rows {
		rows[i].PlaintextFallback = e.storage[rows[i].Agent] == "fallback"
		rows[i].StoragePending = e.storage[rows[i].Agent] == "pending"
	}
	b, err := json.Marshal(rows)
	return string(b), err
}
func (e *exitEngines) server() exit.Server {
	return exit.Server{Attest: e.attest, Engines: e, Providers: e, Limits: e, Catalog: e, CatalogBy: e.catalogBy, Windows: &e.windows, Answers: &e.answers, Database: e.database}
}
func (e *exitEngines) Available(_ context.Context, id string) (bool, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.states[id]
	if e.nodeHosted {
		p := e.policy[id]
		return s.Allowed && p.Bridges, s.Own && p.Bridges && e.sameHome(id)
	}
	return s.Allowed, s.Own
}
func (e *exitEngines) Engine(id string) bridge.Engine {
	if p := e.plugins[id]; p != nil {
		return p
	}
	return nil
}
func (e *exitEngines) Offered() []exit.Offered {
	e.mu.Lock()
	storage := e.storage
	e.mu.Unlock()
	out := []exit.Offered{}
	for _, id := range []string{"claude", "codex"} {
		if p := e.plugins[id]; p != nil {
			out = append(out, exit.Offered{ID: id, Protection: apppb.EngineProtection_ENGINE_PROTECTION_STANDARD, Name: id, GlobalInstructions: p.BridgeGlobalInstructions(), PlaintextFallback: storage[id] == "fallback"})
		}
	}
	return out
}
func (e *exitEngines) Models(_ context.Context) map[string][]*apppb.Model {
	e.mu.Lock()
	defer e.mu.Unlock()
	return maps.Clone(e.models)
}

func loadExitProviders(providers string) ([]exitProvider, error) {
	var entries []exitProvider
	if providers != "" {
		f, err := openExitProviderFile(providers, false)
		if err != nil {
			return nil, err
		}
		b, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
		_ = f.Close()
		if err != nil {
			return nil, err
		}
		if len(b) > 1<<20 {
			return nil, errors.New("provider file is too large")
		}
		if err = json.Unmarshal(b, &entries); err != nil {
			return nil, err
		}
		if len(entries) > exit.MaxEntries {
			return nil, errors.New("too many Exit providers")
		}
		seen := map[string]bool{}
		for _, entry := range entries {
			p := entry.Provider
			if !validExitProvider(entry) || seen[entry.Agent+":"+p.ID] {
				return nil, errors.New("invalid Exit provider")
			}
			seen[entry.Agent+":"+p.ID] = true
		}
	}
	return entries, nil
}

func (e *exitEngines) reload(file string) (err error) {
	defer func() {
		if err != nil {
			e.mu.Lock()
			e.providers = nil
			e.mu.Unlock()
		}
	}()
	entries, err := loadExitProviders(file)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		p := e.plugins[entry.Agent]
		if p == nil {
			return errors.New("exit agent unavailable")
		}
		if entry.Provider.Kind == apppb.ProviderKind_PROVIDER_KIND_ACCOUNT && !p.ClaudeAccount() || entry.Provider.Kind != apppb.ProviderKind_PROVIDER_KIND_ACCOUNT && !slices.Contains(p.ProviderDialects(), entry.Provider.Dialect) {
			return errors.New("exit provider dialect unavailable")
		}
	}
	return e.replaceProviders(entries)
}

func (e *exitEngines) setPolicy(rows []exit.LendingPolicy) error {
	if len(rows) > 2 {
		return errors.New("too many lending policies")
	}
	next := map[string]exit.LendingPolicy{}
	homes := map[string]string{}
	for _, p := range rows {
		if p.Agent != "claude" && p.Agent != "codex" {
			return errors.New("unknown lending agent")
		}
		if _, ok := next[p.Agent]; ok {
			return errors.New("duplicate lending agent")
		}
		if len(p.HomeAccount) > 64 || len(p.HomeVersion) > 16 || !validPolicyPlans(p) {
			return errors.New("invalid lending plans")
		}
		next[p.Agent] = p
		homes["home:"+p.Agent] = p.HomeVersion + "\x00" + p.HomeAccount
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.nodeHosted && e.database != nil && (e.homeSources == nil || !maps.Equal(e.homeSources, homes)) {
		if err := e.database.BindPlans(true, homes); err != nil {
			return err
		}
		e.homeSources = homes
	}
	e.policy = next
	return nil
}
