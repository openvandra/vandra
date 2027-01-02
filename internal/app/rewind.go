package app

import (
	"bytes"
	"context"
	"strings"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func (a *App) rewindCmd(ctx context.Context, c state.Call) error {
	m := &apppb.RewindSession{}
	if err := proto.Unmarshal(c.Payload, m); err != nil {
		return invalid("malformed payload")
	}
	return a.rewindCtx(ctx, c.Tx, m)
}

// rewind takes an idle session back to before one of its user's messages:
// it becomes a copy, yet to be made, of the agent's session it continued,
// kept through m's item, or a new one if none is kept. Its agent makes the
// copy on the next turn, through its own interface, as for any copy; the
// agent's session it leaves is free to be continued again, as after the
// agent moves on by itself. The turns from m's on are marked rewound.
func (a *App) rewind(tx state.Tx, m *apppb.RewindSession) error {
	return a.rewindCtx(context.Background(), tx, m)
}

func (a *App) rewindCtx(ctx context.Context, tx state.Tx, m *apppb.RewindSession) error {
	if len(m.GetAt()) > maxItemID {
		return invalid("at is too long")
	}
	if m.GetTurn() != "" && !validTurnID(m.GetTurn()) {
		return invalid("turn must be a turn's id")
	}
	if m.GetExpectedLastTurn() != "" {
		if !validTurnID(m.GetExpectedLastTurn()) {
			return invalid("expected_last_turn must be a turn's id")
		}
		if m.GetTurn() == "" {
			return invalid("turn is required when expected_last_turn is set")
		}
	}
	s, err := loadSession(tx, m.GetSessionId())
	if err != nil {
		return err
	}
	forking, ok := as[Forking](a.agent(s.GetAgent()))
	if !ok {
		return &state.Rejection{Code: "unavailable", Message: "agent " + s.GetAgent() + " cannot take a conversation back on this Node"}
	}
	if s.GetElsewhere() != nil {
		return &state.Rejection{Code: "elsewhere", Message: "the session runs outside this Node; take it over first"}
	}
	if s.GetState() != apppb.SessionState_SESSION_STATE_IDLE {
		return &state.Rejection{Code: "busy", Message: "stop the turn before taking the conversation back"}
	}
	a.mu.Lock()
	_, stopping := a.stopping[s.GetId()]
	_, asked := a.stopAsks[s.GetId()]
	switching := a.switching[s.GetId()]
	a.mu.Unlock()
	if switching {
		return &state.Rejection{Code: "busy", Message: "session is switching accounts; retry in a moment"}
	}
	if stopping || asked {
		return &state.Rejection{Code: "busy", Message: "the session's process is being stopped or started"}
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
	var deleteTurn *apppb.Turn
	if m.GetExpectedLastTurn() != "" {
		deleteTurn, err = a.checkDeleteRewindState(tx, s, m.GetTurn(), m.GetExpectedLastTurn())
		if err != nil {
			return err
		}
	}
	// One taken back already, and not continued since, is still a copy of
	// the session it was taken back from.
	from := s.GetNative()
	if from == "" {
		from = s.GetForkFrom()
	}
	if from == "" {
		return invalid("the conversation has nothing to take back yet")
	}
	target := ref(s)
	target.Native, target.ForkFrom, target.ForkAt = "", from, m.GetAt()
	if err := checkFork(forking, target); err != nil {
		return err
	}
	if err := forking.PrepareRewind(ref(s)); err != nil {
		return &state.Rejection{Code: "busy", Message: err.Error()}
	}
	// Verify the authoritative transcript head and adjacent cut point after
	// PrepareRewind has quiesced any active process for this session.
	if deleteTurn != nil {
		if err := a.checkDeleteRewindCut(ctx, s, deleteTurn, m.GetAt()); err != nil {
			return err
		}
	}
	if s.GetNative() != "" {
		if err := unbindNative(tx, s); err != nil {
			return err
		}
	}
	s.Native, s.ForkFrom, s.ForkAt = "", from, m.GetAt()
	if m.GetAt() == "" {
		s.ForkFrom = ""
		s.PriorNatives = nil
	}
	s.Rewinds++
	s.LastTurn, s.Retry = nil, nil
	if m.GetTurn() != "" {
		if err := rewound(tx, s, m.GetTurn()); err != nil {
			return err
		}
	}
	if err := sessionRewound(tx, s, m.GetTurn()); err != nil {
		return err
	}
	// After this commits, the session's transcript is looked up again.
	a.touch(s.GetId())
	return saveSession(tx, s)
}

// rewound marks s's turns from turn id from on as rewound.
func rewound(tx state.Tx, s *apppb.Session, from string) error {
	var external *apppb.Turn
	if strings.HasPrefix(from, "x") {
		var ok bool
		var err error
		external, ok, err = loadTurn(tx, s.GetId(), from)
		if err != nil {
			return err
		}
		if !ok || !external.GetExternal() {
			return invalid("the external turn is no longer in the conversation")
		}
	}
	for n := s.GetTurns(); n > 0; n-- {
		if external == nil && turnID(n) < from {
			break
		}
		r, ok, err := loadTurn(tx, s.GetId(), turnID(n))
		if err != nil {
			return err
		}
		if !ok || r.GetRewound() || r.GetDismissed() {
			continue
		}
		// External ids are transcript offsets, not Node sequence numbers.
		// Only positions in the same epoch can be compared. External
		// records themselves are rebuilt when the transcript changes.
		if external != nil && (!bytes.Equal(r.GetEpoch(), external.GetEpoch()) || r.GetStart() < external.GetStart()) {
			continue
		}
		r.Rewound = true
		if err := saveTurn(tx, s.GetId(), r); err != nil {
			return err
		}
	}
	return nil
}

// checkDeleteRewindState verifies inside the transaction that target is still
// the latest active turn (matching expectedLast), is a failed active turn, and
// has no recorded external turn after it.
func (a *App) checkDeleteRewindState(tx state.Tx, s *apppb.Session, target, expectedLast string) (*apppb.Turn, error) {
	if strings.HasPrefix(target, "x") || strings.HasPrefix(expectedLast, "x") {
		return nil, &state.Rejection{Code: "conflict", Message: "only recorded failed turns can be deleted"}
	}
	if target != expectedLast {
		return nil, &state.Rejection{Code: "conflict", Message: "only the latest failed turn can be deleted"}
	}
	t, ok, err := loadTurn(tx, s.GetId(), target)
	if err != nil {
		return nil, err
	}
	if !ok || t.GetRewound() || t.GetDismissed() {
		return nil, &state.Rejection{Code: "conflict", Message: "the failed turn is no longer in the conversation"}
	}
	if t.GetOutcome().GetStatus() != apppb.TurnStatus_TURN_STATUS_FAILED {
		return nil, &state.Rejection{Code: "conflict", Message: "only failed turns can be deleted"}
	}
	latest := ""
	var latestTurn *apppb.Turn
	for n := s.GetTurns(); n > 0; n-- {
		tid := turnID(n)
		r, ok, err := loadTurn(tx, s.GetId(), tid)
		if err != nil {
			return nil, err
		}
		if !ok || r.GetRewound() || r.GetDismissed() {
			continue
		}
		latest = tid
		latestTurn = r
		break
	}
	if latest != expectedLast || latestTurn == nil {
		return nil, &state.Rejection{Code: "conflict", Message: "the conversation changed before this failed message could be deleted"}
	}
	if err := checkNoExternalAfter(tx, s.GetId(), latestTurn); err != nil {
		return nil, err
	}
	return latestTurn, nil
}

func checkNoExternalAfter(tx state.Tx, sessionID string, latestTurn *apppb.Turn) error {
	if b, ok, err := tx.Get(turnScans, sessionID); err != nil {
		return err
	} else if ok {
		var scan apppb.TurnScan
		if proto.Unmarshal(b, &scan) == nil {
			if strings.HasPrefix(scan.GetOwner(), "x") {
				ext, ok, err := loadTurn(tx, sessionID, scan.GetOwner())
				if err != nil {
					return err
				}
				if ok && !ext.GetRewound() && !ext.GetDismissed() &&
					(latestTurn.End == nil || !bytes.Equal(ext.GetEpoch(), latestTurn.GetEpoch()) || ext.GetStart() >= latestTurn.GetEnd()) {
					return &state.Rejection{Code: "conflict", Message: "the conversation changed before this failed message could be deleted"}
				}
			}
			if scan.GetScanned() > 0 && (latestTurn.End == nil || !bytes.Equal(scan.GetEpoch(), latestTurn.GetEpoch()) || scan.GetScanned() > latestTurn.GetEnd()) {
				return &state.Rejection{Code: "conflict", Message: "the conversation changed before this failed message could be deleted"}
			}
		}
	}
	return nil
}

// checkDeleteRewindCut verifies after PrepareRewind that no external work was
// appended past latestTurn and that at matches the immediately preceding cut.
func (a *App) checkDeleteRewindCut(ctx context.Context, s *apppb.Session, latestTurn *apppb.Turn, at string) error {
	if a.transcripts == nil {
		return nil
	}
	epoch, head, expectedAt, cutOK, err := a.transcripts.deleteCutPoint(ctx, s.GetId(), ref(s), a.agent(s.GetAgent()), latestTurn.GetEpoch(), latestTurn.GetStart())
	if err != nil {
		return err
	}
	if latestTurn.End == nil || len(epoch) == 0 || !bytes.Equal(epoch, latestTurn.GetEpoch()) || head > latestTurn.GetEnd() {
		return &state.Rejection{Code: "conflict", Message: "the conversation changed before this failed message could be deleted"}
	}
	if !cutOK || at != expectedAt {
		return &state.Rejection{Code: "conflict", Message: "cut point does not match the item before this failed message"}
	}
	return nil
}

// validTurnID accepts Node sequence ids and transcript-scanned offset ids.
func validTurnID(id string) bool {
	id = strings.TrimPrefix(id, "x")
	if len(id) != 16 {
		return false
	}
	for _, c := range id {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
