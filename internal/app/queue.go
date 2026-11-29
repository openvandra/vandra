package app

import (
	"slices"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

const (
	// maxQueued and maxQueuedBytes bound a session's queue.
	maxQueued      = 16
	maxQueuedBytes = 256 << 10
)

// submit is the one way a message or command reaches a session: an idle
// one starts it at once, ahead of a queue left waiting; otherwise it waits
// in the queue, first with ahead. Its caller holds the session's
// transaction, so the session cannot go idle in between. It reports
// whether s changed, to be saved.
func (a *App) submit(tx state.Tx, s *apppb.Session, m *apppb.QueuedMessage, ahead bool) (bool, error) {
	if err := mayRun(tx, s, useOf(m)); err != nil {
		return false, err
	}
	q, err := loadQueue(tx, s.GetId())
	if err != nil {
		return false, err
	}
	idle := s.GetState() == apppb.SessionState_SESSION_STATE_IDLE
	// A message goes on in place of a failed turn's pending resume.
	took := a.takeRetry(s, m)
	if err := q.add(m, idle, ahead); err != nil {
		return false, err
	}
	if idle {
		a.started(s)
	}
	return idle || took, nil
}

// started marks s busy with its starting entry, before the Node hands it
// to the agent.
func (a *App) started(s *apppb.Session) {
	s.State = apppb.SessionState_SESSION_STATE_RUNNING
	s.ActiveMs = time.Now().UnixMilli()
	// Asking a turn of an archived session lists it again.
	s.Unlisted = false
	a.touch(s.GetId())
}

// next starts the queue's first entry, once per turn that ended letting
// it.
func (a *App) next(tx state.Tx, s *apppb.Session) error {
	q, err := loadQueue(tx, s.GetId())
	if err != nil || len(q.index.GetOrder()) == 0 {
		return err
	}
	m, err := q.entry(q.index.GetOrder()[0])
	if err != nil {
		return err
	}
	if err := q.start(m); err != nil {
		return err
	}
	a.started(s)
	return nil
}

func (a *App) unqueue(tx state.Tx, m *apppb.Unqueue) error {
	s, err := loadSession(tx, m.GetSessionId())
	if err != nil {
		return err
	}
	q, err := loadQueue(tx, s.GetId())
	if err != nil {
		return err
	}
	e, err := q.queued(m.GetId())
	if err != nil {
		return err
	}
	if e == nil {
		return &state.Rejection{Code: "not_found", Message: "no such queued message"}
	}
	if !m.GetRun() {
		// Dropped: an ask it carried will not be answered.
		if err := a.settleCarried(tx, s.GetId(), e.GetMessages(), apppb.TurnStatus_TURN_STATUS_CANCELLED, "", ""); err != nil {
			return err
		}
		return q.remove(e)
	}
	if s.GetState() != apppb.SessionState_SESSION_STATE_IDLE {
		if a.steerable(s, e) {
			return a.steer(q, s, e)
		}
		// What cannot go into the turn goes next after it.
		q.unlink(e)
		q.index.Order = slices.Insert(q.index.Order, 0, e.GetId())
		q.index.Bytes += int64(len(e.GetText()))
		return q.save()
	}
	if a.agent(s.GetAgent()) == nil {
		return &state.Rejection{Code: "unavailable", Message: "agent " + s.GetAgent() + " is not available on this Node"}
	}
	if _, ok := as[Compactor](a.agent(s.GetAgent())); e.GetCommand().GetCompact() != nil && !ok {
		return &state.Rejection{Code: "unavailable", Message: "agent " + s.GetAgent() + " cannot compact on this Node"}
	}
	if err := q.start(e); err != nil {
		return err
	}
	a.started(s)
	return saveSession(tx, s)
}
