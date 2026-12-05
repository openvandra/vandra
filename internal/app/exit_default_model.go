package app

import (
	"errors"
	"slices"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
)

// exitDefault names, for s through an Exit with no model chosen, the
// Exit's own default before its turn starts. The Exit makes the request,
// so the model is the one it offers; left unnamed, this Node's agent
// would ask for its own default, which the Exit may not offer. refused
// says why the turn cannot start: the Exit has not listed its models yet,
// or s's effort is not one its default has.
func (a *App) exitDefault(tx state.Tx, s *apppb.Session) (refused string, _ error) {
	if s.GetModel() != "" || s.GetProvider() == "" {
		return "", nil
	}
	p, err := loadProvider(tx, s.GetProvider())
	if isNotFound(err) {
		// Gone: the turn fails as for any provider gone.
		return "", nil
	}
	if err != nil || p.GetExitId() == "" {
		return "", err
	}
	err = a.chooseModel(tx, s, s.GetProvider(), "", s.GetEffort())
	var rejection *state.Rejection
	if errors.As(err, &rejection) {
		return rejection.Message, nil
	}
	if err == nil && s.GetModel() == "" {
		a.askExitModels(p.GetExitId())
		return "the Exit has not said yet which models it offers: try again shortly", nil
	}
	return "", err
}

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

// askExitModels has Exit id listed again soon, without waiting for it.
func (a *App) askExitModels(id string) {
	d := &a.exitDiscovery
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.refresh != nil {
		select {
		case d.refresh <- id:
		default:
		}
	}
}
