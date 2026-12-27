package agyacp

import (
	"context"
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"time"

	"github.com/openvandra/vandra/internal/app/acp"
	"github.com/openvandra/vandra/internal/app/internal/agentfind"
)

// Locate-only discovery deliberately skips --version. Scope the model
// cache to the installed executable without starting it or storing its path.
// Leave the real version alone for plan reads and other consumers.
func (cfg Config) modelCacheVersion() string {
	if cfg.AgyVersion != "" || !filepath.IsAbs(cfg.Path) {
		return cfg.AgyVersion
	}
	stamp := agentfind.StampPath(cfg.Path)
	if stamp.Fingerprint == "" {
		return ""
	}
	return fmt.Sprintf("file:%x", sha256.Sum256([]byte(stamp.Fingerprint)))
}

// closeTimeout bounds closing the session discovery opened.
const closeTimeout = 5 * time.Second

// DiscoverModels refreshes the default login on an explicit request.
func (a *Agent) DiscoverModels(ctx context.Context) error {
	return a.defaultRT.discoverModels(ctx)
}

type modelDiscovery struct {
	done    chan struct{}
	err     error
	aborted bool
}

// A complete cache can still be stale. Share only an overlapping query on
// this account. A caller whose leader was canceled can make its own query.
func (rt *accountRuntime) discoverModels(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		rt.discoverMu.Lock()
		if current := rt.discovery; current != nil {
			rt.discoverMu.Unlock()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-current.done:
				if current.aborted {
					continue
				}
				return current.err
			}
		}
		current := &modelDiscovery{done: make(chan struct{})}
		rt.discovery = current
		rt.discoverMu.Unlock()

		current.err = rt.queryModels(ctx)
		current.aborted = current.err != nil && ctx.Err() != nil
		rt.discoverMu.Lock()
		rt.discovery = nil
		close(current.done)
		rt.discoverMu.Unlock()
		return current.err
	}
}

// One empty session learns the current choices and tier. Only missing
// thinking levels whose backoff has expired need a per-model probe.
func (rt *accountRuntime) queryModels(ctx context.Context) error {
	now := rt.agent.now()
	rt.cancelIdleReap()
	done := rt.acp.EnterActivity()
	defer done()
	p, err := rt.acp.Process(ctx)
	if err != nil {
		return err
	}
	setup, err := p.NewSession(ctx, rt.dir)
	if err != nil {
		return classifyTurnError(rt.id, err)
	}
	rt.setup(setup, true)
	err = rt.probe(ctx, p, setup, now)
	closing, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeTimeout)
	defer cancel()
	if rt.acp.Initialized().AgentCapabilities.SessionCapabilities.Close != nil {
		_ = p.CloseSession(closing, setup.SessionID)
	}
	return err
}

// probe chooses in turn, in the session setup opened, each model whose
// levels are not known and whose wait is over, learning its levels from
// what the agent says then. A model is probed only once agy is seen to
// run it; one that failed waits before it is probed again, from when it
// failed. Should ctx end, it stops, the waits as they were for the models
// it did not probe.
func (rt *accountRuntime) probe(ctx context.Context, p *acp.Process, setup acp.SessionSetup, start time.Time) error {
	modelOpt := findOption(setup.ConfigOptions, modelOption)
	if modelOpt == nil {
		return nil
	}
	unprobed, _ := rt.keptModels.Unprobed()
	unknown := make(map[string]bool, len(unprobed))
	for _, m := range unprobed {
		unknown[m] = true
	}
	// Only the catalog's unknown models are kept waiting, so waits are as
	// many as models at most.
	waits := probeWaits{}
	for _, v := range modelOpt.Options {
		k := probeKey{rt.agent.cfg.AgyVersion, v.Value}
		if pw, ok := rt.waits[k]; ok && unknown[v.Value] {
			waits[k] = pw
		}
	}
	defer func() { rt.waits = waits }()
	optionID := modelOpt.ID
	for _, v := range modelOpt.Options {
		k := probeKey{rt.agent.cfg.AgyVersion, v.Value}
		if !unknown[v.Value] || waits.waiting(k, start) {
			continue
		}
		opts, err := p.SetConfigOption(ctx, setup.SessionID, optionID, v.Value)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			waits.failed(k, rt.agent.now())
			continue
		}
		rt.keptModels.KeepConfig(opts)
		// The agent may offer the model option under another ID now.
		now := findOption(opts, modelOption)
		if now != nil {
			optionID = now.ID
		}
		if now == nil || now.Current() != v.Value {
			waits.failed(k, rt.agent.now())
			continue
		}
		delete(waits, k)
	}
	return nil
}

func findOption(opts []acp.ConfigOption, name string) *acp.ConfigOption {
	for i := range opts {
		if opts[i].Category == name || opts[i].ID == name {
			return &opts[i]
		}
	}
	return nil
}
