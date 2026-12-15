package agyacp

import (
	"context"

	"github.com/Bowl42/vandra/internal/app/acp"
)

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
	if modelOpt := findOption(setup.ConfigOptions, modelOption); modelOpt != nil {
		unprobed, _ = a.Unprobed()
		unknown := make(map[string]bool, len(unprobed))
		for _, m := range unprobed {
			unknown[m] = true
		}
		// Only the catalog's models are kept waiting, so waits are as many
		// as models at most.
		waits := probeWaits{}
		for _, v := range modelOpt.Options {
			k := probeKey{a.agyVersion, v.Value}
			if !unknown[v.Value] {
				continue
			}
			if pw, ok := a.waits[k]; ok {
				waits[k] = pw
			}
			if waits.waiting(k, now) {
				continue
			}
			opts, err := p.SetConfigOption(ctx, setup.SessionID, modelOpt.ID, v.Value)
			if err != nil {
				waits.failed(k, now)
				continue
			}
			delete(waits, k)
			a.KeepConfig(opts)
		}
		a.waits = waits
	}
	if a.Initialized().AgentCapabilities.SessionCapabilities.Close != nil {
		_ = p.CloseSession(ctx, setup.SessionID)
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
