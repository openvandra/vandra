package app

import (
	"bytes"
	"strings"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// rewind takes an idle session back to before one of its user's messages:
// it becomes a copy, yet to be made, of the agent's session it continued,
// kept through m's item, or a new one if none is kept. Its agent makes the
// copy on the next turn, through its own interface, as for any copy; the
// agent's session it leaves is free to be continued again, as after the
// agent moves on by itself. The turns from m's on are marked rewound.
func (a *App) rewind(tx state.Tx, m *apppb.RewindSession) error {
	if len(m.GetAt()) > maxItemID {
		return invalid("at is too long")
	}
	if m.GetTurn() != "" && !validTurnID(m.GetTurn()) {
		return invalid("turn must be a turn's id")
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
		if !ok || r.GetRewound() {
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
