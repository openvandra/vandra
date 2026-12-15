package agyacp

import (
	"context"
	"time"

	"github.com/Bowl42/vandra/internal/app/acp"
)

// closeTimeout bounds closing the session discovery opened.
const closeTimeout = 5 * time.Second

// DiscoverModels opens one empty session to learn the account's catalog
// and the thinking levels of each model not yet known, only when a person
// opens the picker. It sends no prompt. A model that could not be probed
// stays unknown, offering no levels, and is probed again once its wait
// is over.
func (a *Agent) DiscoverModels(ctx context.Context) error {
	a.discoverMu.Lock()
	defer a.discoverMu.Unlock()
	now := a.now()
	unprobed, known := a.Unprobed()
	if known {
		due := false
		for _, m := range unprobed {
			due = due || !a.waits.waiting(probeKey{a.agyVersion, m}, now)
		}
		if !due {
			return nil
		}
	}
	p, err := a.Process(ctx)
	if err != nil {
		return err
	}
	setup, err := p.NewSession(ctx, a.dir)
	if err != nil {
		return err
	}
	a.setup(setup, true)
	err = a.probe(ctx, p, setup, now)
	closing, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeTimeout)
	defer cancel()
	if a.Initialized().AgentCapabilities.SessionCapabilities.Close != nil {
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
func (a *Agent) probe(ctx context.Context, p *acp.Process, setup acp.SessionSetup, start time.Time) error {
	modelOpt := findOption(setup.ConfigOptions, modelOption)
	if modelOpt == nil {
		return nil
	}
	unprobed, _ := a.Unprobed()
	unknown := make(map[string]bool, len(unprobed))
	for _, m := range unprobed {
		unknown[m] = true
	}
	// Only the catalog's unknown models are kept waiting, so waits are as
	// many as models at most.
	waits := probeWaits{}
	for _, v := range modelOpt.Options {
		k := probeKey{a.agyVersion, v.Value}
		if pw, ok := a.waits[k]; ok && unknown[v.Value] {
			waits[k] = pw
		}
	}
	defer func() { a.waits = waits }()
	optionID := modelOpt.ID
	for _, v := range modelOpt.Options {
		k := probeKey{a.agyVersion, v.Value}
		if !unknown[v.Value] || waits.waiting(k, start) {
			continue
		}
		opts, err := p.SetConfigOption(ctx, setup.SessionID, optionID, v.Value)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			waits.failed(k, a.now())
			continue
		}
		a.KeepConfig(opts)
		// The agent may offer the model option under another ID now.
		now := findOption(opts, modelOption)
		if now != nil {
			optionID = now.ID
		}
		if now == nil || now.Current() != v.Value {
			waits.failed(k, a.now())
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
