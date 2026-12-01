package app

import (
	"errors"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// ErrEarlierWork refuses different settings while an earlier process may
// still be working. Stopping the session process permits a fresh start.
var ErrEarlierWork = errors.New("earlier work is still using different settings")

func failureCode(err error) string {
	if errors.Is(err, ErrEarlierWork) {
		return "earlier_work"
	}
	return ""
}

func providerFailure(tx state.Tx, s *apppb.Session) (*apppb.TurnOutcome, error) {
	o := outcome(apppb.TurnStatus_TURN_STATUS_FAILED, "This provider is unavailable")
	o.Code = "provider_unavailable"
	p, err := loadProvider(tx, s.GetProvider())
	if isNotFound(err) {
		return o, nil
	}
	if err != nil {
		return nil, err
	}
	o.ProviderName = p.GetName()
	return o, nil
}
