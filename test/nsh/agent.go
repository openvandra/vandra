package main

import (
	"context"
	"errors"
	"sync"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/agentplugin"
	"github.com/openvandra/vandra/internal/app/fakeagent"
)

// fixtureAgent advertises only synthetic provider and recovery capabilities.
type fixtureAgent struct {
	fakeagent.Agent
	mu      sync.Mutex
	outside string
}

func (*fixtureAgent) ProviderDialects() []string { return []string{"openai.responses"} }
func (*fixtureAgent) ClaudeAccount() bool        { return false }
func (a *fixtureAgent) Turn(ctx context.Context, session app.SessionRef, prompt app.Prompt, out app.Output) error {
	if err := a.Agent.Turn(ctx, session, prompt, out); err != nil {
		return err
	}
	if prompt.Text == "synthetic outside" && session.Native != "" {
		a.mu.Lock()
		a.outside = session.Native
		a.mu.Unlock()
	}
	return nil
}
func (a *fixtureAgent) Elsewhere(context.Context) ([]app.Outside, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.outside == "" {
		return nil, nil
	}
	return []app.Outside{{Native: a.outside, Busy: true, Terminal: true}}, nil
}
func (a *fixtureAgent) TakeOver(_ context.Context, native string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if native != a.outside {
		return errors.New("synthetic process already ended")
	}
	a.outside = ""
	return nil
}

// Only the recovery test injects a failure before the plugin submission boundary.
type recoveryAgent struct{ *agentplugin.Plugin }

func (a recoveryAgent) Turn(ctx context.Context, session app.SessionRef, prompt app.Prompt, out app.Output) error {
	if prompt.Text == "synthetic temporary failure" {
		return errors.New("503 Synthetic service unavailable")
	}
	return a.Plugin.Turn(ctx, session, prompt, out)
}
