package app

import (
	"bytes"
	"context"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func loadSession(tx state.Tx, id string) (*apppb.Session, error) {
	b, ok, err := tx.Get(sessions, id)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, &state.Rejection{Code: "not_found", Message: "no session " + id}
	}
	s := &apppb.Session{}
	return s, proto.Unmarshal(b, s)
}

// saveSession writes s, reporting changes to its settings, archival or status.
func saveSession(tx state.Tx, s *apppb.Session) error {
	b, err := proto.Marshal(s)
	if err != nil {
		return err
	}
	old, ok, err := tx.Get(sessions, s.GetId())
	if err != nil {
		return err
	}
	if ok && !bytes.Equal(old, b) {
		if err := sessionChanged(tx, old, s); err != nil {
			return err
		}
	}
	return tx.Put(sessions, s.GetId(), b)
}

// saveIf saves s if it changed.
func saveIf(tx state.Tx, s *apppb.Session, changed bool) error {
	if !changed {
		return nil
	}
	return saveSession(tx, s)
}

func outcome(status apppb.TurnStatus, msg string) *apppb.TurnOutcome {
	return &apppb.TurnOutcome{Status: status, Error: msg}
}

// stopped marks s's turn over, as of now, which the sidebar lists it by.
func stopped(s *apppb.Session) {
	s.State = apppb.SessionState_SESSION_STATE_IDLE
	s.StoppedMs = time.Now().UnixMilli()
}

// transcriptRef is s as its transcript is read: a copy yet to be made reads as
// its original.
func transcriptRef(s *apppb.Session) SessionRef {
	r := ref(s)
	if r.Native == "" && r.ForkFrom != "" {
		r.Native, r.ForkFrom, r.ForkAt = r.ForkFrom, "", ""
	}
	return r
}

func ref(s *apppb.Session) SessionRef {
	var priors []PriorNative
	if list := s.GetPriorNatives(); len(list) > 0 {
		start := max(0, len(list)-maxCopied)
		priors = make([]PriorNative, 0, len(list)-start)
		for _, p := range list[start:] {
			if p.GetNative() != "" && p.GetSize() >= 0 {
				priors = append(priors, PriorNative{Native: p.GetNative(), Size: p.GetSize()})
			}
		}
	}
	return SessionRef{ID: s.GetId(), Cwd: s.GetCwd(), Native: s.GetNative(), PriorNatives: priors, ForkFrom: s.GetForkFrom(), ForkAt: s.GetForkAt(), Rewinds: s.GetRewinds(),
		Permission: s.GetPermission(), Model: s.GetModel(), Effort: s.GetEffort(), ClaudeAutoMemory: s.GetClaudeAutoMemory()}
}

// lookup reads session id outside any command, for readers without a Tx,
// and finds its agent. A session whose agent the Node lacks is not found.
// A fork yet to be made reads as its original, whose transcript it shows.
func (a *App) lookup(ctx context.Context, id string) (SessionRef, Agent, bool, error) {
	var r SessionRef
	var agent Agent
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, id)
		if isNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		r, agent = transcriptRef(s), a.agent(s.GetAgent())
		return nil
	})
	return r, agent, agent != nil, err
}
