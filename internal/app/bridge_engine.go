package app

import (
	"errors"

	"github.com/Bowl42/vandra/internal/apppb"
)

// engineWith is p as agent answers bridges with it: never a bridge itself,
// so that bridges do not lead on from Node to Node, and only a provider
// the agent can use.
func (a *App) engineWith(agent string, p *apppb.Provider) (*Provider, error) {
	if p.GetKind() == apppb.ProviderKind_PROVIDER_KIND_BRIDGE {
		return nil, errors.New("a bridge does not answer another")
	}
	d, ok := a.dialectFor(agent, p)
	if !ok {
		return nil, errors.New(agent + " cannot use " + p.GetName())
	}
	return a.reached(p, d)
}
