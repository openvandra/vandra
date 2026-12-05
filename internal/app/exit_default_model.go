package app

import (
	"slices"

	"github.com/Bowl42/vandra/internal/apppb"
)

// exitDefaultModel is the model Exit bridge p offers first, as the Exit
// last listed it, "" if not yet listed: its provider's first, or for its agent's
// own sign-in the one its default stands for. A session through an Exit names it
// rather than leave the model to its own agent, whose default the Exit may
// not offer.
func (a *App) exitDefaultModel(p *apppb.Provider) string {
	d := &a.exitDiscovery
	d.mu.Lock()
	engines := d.entries[p.GetExitId()].engines
	d.mu.Unlock()
	i := slices.IndexFunc(engines.GetEngines(), func(e *apppb.Engine) bool { return e.GetAgent() == p.GetEngine() })
	if i < 0 {
		return ""
	}
	e := engines.GetEngines()[i]
	if p.GetEngineProvider() == "" {
		return namedDefault(e.GetModels())
	}
	j := slices.IndexFunc(e.GetProviders(), func(x *apppb.EngineProvider) bool { return x.GetId() == p.GetEngineProvider() })
	if j < 0 || len(e.GetProviders()[j].GetModels()) == 0 {
		return ""
	}
	return e.GetProviders()[j].GetModels()[0]
}
