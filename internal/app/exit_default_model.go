package app

import (
	"errors"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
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
