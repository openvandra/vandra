package agyacp

import "context"

// DiscoverModels opens one empty session to learn the account's catalog,
// only when a person opens the picker. It sends no prompt.
func (a *Agent) DiscoverModels(ctx context.Context) error {
	a.discoverMu.Lock()
	defer a.discoverMu.Unlock()
	models, _ := a.Models(ctx)
	if a.discovered || len(models) > 1 {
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
	if a.Initialized().AgentCapabilities.SessionCapabilities.Close != nil {
		_ = p.CloseSession(ctx, setup.SessionID)
	}
	return nil
}
