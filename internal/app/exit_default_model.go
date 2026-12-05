package app

import (
	"slices"

	"github.com/Bowl42/vandra/internal/apppb"
)

// exitOffered is what Exit bridge p offers, as the Exit last listed it:
// its agent's own sign-in's models, or its provider's ids; not known
// until listed.
func (a *App) exitOffered(p *apppb.Provider) (list []*apppb.Model, known bool) {
	d := &a.exitDiscovery
	d.mu.Lock()
	engines := d.entries[p.GetExitId()].engines
	d.mu.Unlock()
	i := slices.IndexFunc(engines.GetEngines(), func(e *apppb.Engine) bool { return e.GetAgent() == p.GetEngine() })
	if i < 0 {
		return nil, false
	}
	e := engines.GetEngines()[i]
	if p.GetEngineProvider() == "" {
		return e.GetModels(), true
	}
	j := slices.IndexFunc(e.GetProviders(), func(x *apppb.EngineProvider) bool { return x.GetId() == p.GetEngineProvider() })
	if j < 0 {
		return nil, false
	}
	for _, id := range e.GetProviders()[j].GetModels() {
		list = append(list, &apppb.Model{Id: id})
	}
	return list, true
}
