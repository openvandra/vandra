package app

import (
	"bytes"
	"context"
	"strings"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// dismissTurnCmd marks a failed, unrecorded turn as dismissed in an idle
// session without touching the agent's native transcript. Because the agent
// never recorded the turn, this works regardless of whether the agent supports
// fork.
func (a *App) dismissTurnCmd(ctx context.Context, c state.Call) error {
	m := &apppb.DismissTurn{}
	if err := proto.Unmarshal(c.Payload, m); err != nil {
		return invalid("malformed payload")
	}
	return a.dismissTurnCtx(ctx, c.Tx, m)
}

func (a *App) dismissTurnCtx(ctx context.Context, tx state.Tx, m *apppb.DismissTurn) error {
	id := m.GetTurn()
	if id == "" || !validTurnID(id) {
		return invalid("turn must be a turn's id")
	}
	expectedLast := m.GetExpectedLastTurn()
	if expectedLast != "" && (!validTurnID(expectedLast) || strings.HasPrefix(expectedLast, "x")) {
		return invalid("expected_last_turn must be a turn's id")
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
		if expectedLast != "" {
			return &state.Rejection{Code: "conflict", Message: "the failed turn is no longer in the conversation"}
		}
		return invalid("the turn is no longer in the conversation")
	}
	if !r.GetUnrecorded() || r.GetOutcome().GetStatus() != apppb.TurnStatus_TURN_STATUS_FAILED {
		return invalid("only failed unrecorded turns can be dismissed")
	}
	// Check whether any later active Node turn follows id.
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
	if expectedLast != "" {
		if id != expectedLast || !latest {
			return &state.Rejection{Code: "conflict", Message: "the conversation changed before this failed message could be retried"}
		}
		if len(s.GetBackground()) > 0 {
			return &state.Rejection{Code: "busy", Message: "background tasks still run in the conversation"}
		}
		q, err := loadQueue(tx, s.GetId())
		if err != nil {
			return err
		}
		if len(q.index.GetOrder()) > 0 {
			return &state.Rejection{Code: "busy", Message: "messages wait in the queue; send or remove them first"}
		}
		if err := checkNoExternalAfter(tx, s.GetId(), r); err != nil {
			return err
		}
		if a.transcripts != nil && s.GetNative() != "" {
			epoch, head, ok, err := a.transcripts.refreshedHead(ctx, s.GetId(), ref(s), a.agent(s.GetAgent()))
			if err != nil {
				return err
			}
			if !ok || r.End == nil || !bytes.Equal(epoch, r.GetEpoch()) || head > r.GetEnd() {
				return &state.Rejection{Code: "conflict", Message: "the conversation changed before this failed message could be retried"}
			}
		}
	}
	r.Dismissed = true
	if err := saveTurn(tx, s.GetId(), r); err != nil {
		return err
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
