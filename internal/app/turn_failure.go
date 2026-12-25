package app

import (
	"errors"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// ErrEarlierWork refuses different settings while an earlier process may
// still be working. Stopping the session process permits a fresh start.
var ErrEarlierWork = errors.New("earlier work is still using different settings")

// ErrTurnStopped ends a turn as requested, without attesting model success.
var ErrTurnStopped = errors.New("the user stopped the turn")

var ErrTransient = errors.New("agent process ended unexpectedly")
var errProviderUnavailable = errors.New("the chosen provider is unavailable")
var errModelUnavailable = errors.New("the chosen model is no longer available")
var errBridgeUnavailable = errors.New("the bridge machine is offline")

func failureCode(err error) string {
	if errors.Is(err, errProviderUnavailable) {
		return "provider_unavailable"
	}
	if errors.Is(err, errModelUnavailable) {
		return "model_unavailable"
	}
	if errors.Is(err, errBridgeUnavailable) {
		return "bridge_unavailable"
	}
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
