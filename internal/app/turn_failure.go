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
var errBridgeUnavailable = errors.New("the bridge machine is offline")

// ErrModelUnavailable refuses an unlisted model before prompt submission.
var ErrModelUnavailable = errors.New("the chosen model is no longer available")

var ErrEffortRequired = errors.New("choose an effort for this model before sending your message")

func failureCode(err error) string {
	if errors.Is(err, errProviderUnavailable) {
		return "provider_unavailable"
	}
	if errors.Is(err, ErrModelUnavailable) {
		return "model_unavailable"
	}
	if errors.Is(err, ErrEffortRequired) {
		return "effort_required"
	}
	if errors.Is(err, errBridgeUnavailable) {
		return "bridge_unavailable"
	}
	if errors.Is(err, ErrEarlierWork) {
		return "earlier_work"
	}
	return ""
}

// Only report reasons the Node can name without quoting a prompt, path,
// credential or arbitrary error from the agent. Also used in the Node log.
func unrecordedNotice(code string) string {
	switch code {
	case "model_unavailable":
		return "The selected model is no longer listed. Refresh the model list or choose another model, then resend your message."
	case "effort_required":
		return "Choose an effort for the selected model, then resend your message."
	case "provider_unavailable":
		return "The selected provider is unavailable. Check the provider before resending your message."
	case "bridge_unavailable":
		return "The bridge machine is offline. Reconnect it or choose another provider."
	case "earlier_work":
		return "Earlier work is still using different settings. Wait for it to finish or stop it before resending your message."
	case "folder_unavailable":
		return folderUnavailableNotice
	default:
		return "The latest turn failed without recording a message in the transcript."
	}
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
