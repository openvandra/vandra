package agyacp

import (
	"context"

	"github.com/Bowl42/vandra/internal/app/acp"
)

// DiscoverModels opens one empty session to learn the account's catalog
// and each model's thinking levels, only when a person opens the picker.
// It sends no prompt.
func (a *Agent) DiscoverModels(ctx context.Context) error {
	a.discoverMu.Lock()
	defer a.discoverMu.Unlock()
	if a.discovered || a.Complete() {
		return nil
	}
	a.discovered = true
	p, err := a.Process(ctx)
	if err != nil {
		return err
	}
	setup, err := p.NewSession(ctx, a.dir)
	if err != nil {
		return err
	}
	a.setup(setup)
	if modelOpt := findOption(setup.ConfigOptions, modelOption); modelOpt != nil {
		cur := modelOpt.Current()
		for _, v := range modelOpt.Options {
			if v.Value == "" || v.Value == cur {
				continue
			}
			opts, err := p.SetConfigOption(ctx, setup.SessionID, modelOpt.ID, v.Value)
			if err != nil {
				continue
			}
			a.KeepConfig(opts)
		}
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
