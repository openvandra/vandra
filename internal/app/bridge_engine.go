package app

import (
	"errors"

	"github.com/openvandra/vandra/internal/apppb"
)

// engineWith is p as agent answers bridges with it: never a bridge itself,
// so that bridges do not lead on from Node to Node, and only a provider
// the agent can use.
func (a *App) engineWith(agent string, p *apppb.Provider) (*Provider, error) {
	if p.GetKind() == apppb.ProviderKind_PROVIDER_KIND_BRIDGE || isLocalAgentAccount(p.GetKind()) {
		return nil, errors.New("a bridge or local agent account does not answer bridges")
	}
	d, ok := a.dialectFor(agent, p)
	if !ok {
		return nil, errors.New(agent + " cannot use " + p.GetName())
	}
	return a.reached(p, d)
}
