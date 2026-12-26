//go:build !linux && !darwin

package agyacp

import (
	"context"
	"errors"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

var errAccountsUnsupported = errors.New("agy-acp: local accounts require Linux or macOS")

// AgentAccounts reports false on platforms without isolated account support.
func (a *Agent) AgentAccounts() bool { return false }

func (a *Agent) recoverAllAccountTokens() {}

func (a *Agent) runtimeFor(_ context.Context, p *app.Provider) (*accountRuntime, error) {
	if p == nil {
		return a.defaultRT, nil
	}
	return nil, errAccountsUnsupported
}

func (a *Agent) runtimeForReattach(_ context.Context, p *app.Provider) (*accountRuntime, error) {
	if p == nil {
		return a.defaultRT, nil
	}
	return nil, errAccountsUnsupported
}

// AccountPlanLimits reads the plan of the default login; added accounts are unsupported.
func (a *Agent) AccountPlanLimits(ctx context.Context, p *app.Provider, afterTurn bool) ([]*apppb.LimitWindow, error) {
	if p == nil {
		return a.defaultRT.plan.PlanLimits(ctx, afterTurn)
	}
	return nil, errAccountsUnsupported
}

// AccountProbe is unsupported on this platform.
func (a *Agent) AccountProbe(context.Context, string, bool) (*apppb.PluginAccountProbeResult, error) {
	return nil, errAccountsUnsupported
}

// AccountSignIn is unsupported on this platform.
func (a *Agent) AccountSignIn(context.Context, string, string, func(context.Context, app.SignInChallenge) (string, error)) (*apppb.PluginAccountSignInResult, error) {
	return nil, errAccountsUnsupported
}

// AccountDelete is unsupported on this platform.
func (a *Agent) AccountDelete(context.Context, string) error {
	return errAccountsUnsupported
}
