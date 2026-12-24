package agyacp

import (
	"context"
	"time"

	"github.com/Bowl42/vandra/internal/app/acp"
)

// closeTimeout bounds closing the session discovery opened.
const closeTimeout = 5 * time.Second

// DiscoverModels opens one empty session on the default login to learn its
// catalog and the thinking levels of each model not yet known, only when a
// person opens the picker.
func (a *Agent) DiscoverModels(ctx context.Context) error {
	return a.defaultRT.discoverModels(ctx, false)
}

// discoverModels opens one empty session on rt to learn the account's catalog,
// tier, and the thinking levels of each model not yet known. It sends no
// prompt. A model that could not be probed stays unknown, offering no levels,
// and is probed again once its wait is over. When learnTier is true, an empty
// session is also opened if the account's tier has not yet been seen in this
// run (such as after sign-in or an explicit refresh).
func (rt *accountRuntime) discoverModels(ctx context.Context, learnTier bool) error {
	rt.discoverMu.Lock()
	defer rt.discoverMu.Unlock()
	now := rt.agent.now()
	unprobed, known := rt.keptModels.Unprobed()
	needTier := false
	if learnTier {
		rt.mu.Lock()
		needTier = rt.tier == (Tier{})
		rt.mu.Unlock()
	}
	if known && !needTier {
		due := false
		for _, m := range unprobed {
			due = due || !rt.waits.waiting(probeKey{rt.agent.cfg.AgyVersion, m}, now)
		}
		if !due {
			return nil
		}
	}
	rt.cancelIdleReap()
	if rt.id != "" {
		defer rt.scheduleIdleReap()
	}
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
