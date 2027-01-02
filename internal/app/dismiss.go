package app

import (
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// dismissTurn marks a failed, unrecorded turn as dismissed in an idle session
// without touching the agent's native transcript. Because the agent never
// recorded the turn, this works regardless of whether the agent supports fork.
func (a *App) dismissTurn(tx state.Tx, m *apppb.DismissTurn) error {
	id := m.GetTurn()
	if id == "" || !validTurnID(id) {
		return invalid("turn must be a turn's id")
	}
	s, err := loadSession(tx, m.GetSessionId())
	if err != nil {
		return err
	}
	if s.GetElsewhere() != nil {
		return &state.Rejection{Code: "elsewhere", Message: "the session runs outside this Node; take it over first"}
	}
	if s.GetState() != apppb.SessionState_SESSION_STATE_IDLE {
		return &state.Rejection{Code: "busy", Message: "stop the turn before dismissing a failed message"}
	}
	r, ok, err := loadTurn(tx, s.GetId(), id)
	if err != nil {
		return err
	}
	if !ok || r.GetRewound() || r.GetDismissed() {
		return invalid("the turn is no longer in the conversation")
	}
	if !r.GetUnrecorded() || r.GetOutcome().GetStatus() != apppb.TurnStatus_TURN_STATUS_FAILED {
		return invalid("only failed unrecorded turns can be dismissed")
	}
	r.Dismissed = true
	if err := saveTurn(tx, s.GetId(), r); err != nil {
		return err
	}
	// Clear LastTurn and Retry when no later active turn follows it.
	latest := true
	for n := s.GetTurns(); n > 0; n-- {
		tid := turnID(n)
		if tid <= id {
			break
		}
		later, ok, err := loadTurn(tx, s.GetId(), tid)
		if err != nil {
			return err
		}
		if ok && !later.GetRewound() && !later.GetDismissed() {
			latest = false
			break
		}
	}
	if latest {
		s.LastTurn = nil
		if s.GetRetry() != nil {
			if err := a.dropRetry(tx, s); err != nil {
				return err
			}
		} else if err := saveSession(tx, s); err != nil {
			return err
		}
	}
	a.touch(s.GetId())
	return nil
}
