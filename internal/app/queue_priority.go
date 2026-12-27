package app

import (
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

func (a *App) startEntry(q *sessionQueue, s *apppb.Session, m *apppb.QueuedMessage, reason apppb.StartReason) error {
	if err := a.admitSession(q.tx, s); err != nil {
		return err
	}
	q.withSession = true
	m.StartReason = reason
	if err := q.start(m); err != nil {
		return err
	}
	a.started(s)
	return nil
}

// finishQueue updates the pause even when shutdown prevents a new turn.
func (a *App) finishQueue(tx state.Tx, s *apppb.Session, cancelled, advance bool) error {
	q, err := loadQueue(tx, s.GetId())
	if err != nil || len(q.index.Order) == 0 {
		return err
	}
	q.withSession = true
	if q.index.Paused != cancelled {
		q.index.Paused = cancelled
		if err := q.save(); err != nil {
			return err
		}
	}
	// One waiting for earlier work starts as it ends.
	if !advance || a.stopPending(s.GetId()) || q.index.WaitingForEarlierWork {
		return nil
	}
	reason := apppb.StartReason_START_REASON_QUEUE
	if cancelled {
		reason = apppb.StartReason_START_REASON_CANCEL_COMPACT
	}
	return a.advanceQueue(q, s, reason)
}

func (a *App) advanceQueue(q *sessionQueue, s *apppb.Session, reason apppb.StartReason) error {
	// What an archived session has queued waits for it to be listed.
	if s.GetUnlisted() {
		return nil
	}
	c, err := q.choose(s, nil)
	if err != nil {
		return err
	}
	return a.dispatchChoice(q, s, c, reason)
}

func (a *App) dispatchChoice(q *sessionQueue, s *apppb.Session, c queueChoice, reason apppb.StartReason) error {
	if c.next == nil {
		return nil
	}
	if stoppedDraft(c.next) {
		q.index.Paused = true
		return q.save()
	}
	if !c.urgent {
		if reason == apppb.StartReason_START_REASON_CANCEL_COMPACT || q.index.Paused {
			return nil
		}
		if reason == apppb.StartReason_START_REASON_IDLE_COMPACT && !c.barrier {
			return nil
		}
		if c.next.GetCommand().GetCompact() == nil {
			reason = apppb.StartReason_START_REASON_QUEUE
		}
	} else if err := q.promote(s, c.next, reason); err != nil {
		return err
	}
	return a.startEntry(q, s, c.next, reason)
}

func (q *sessionQueue) compactFirst(s *apppb.Session) (bool, error) {
	c, err := q.choose(s, nil)
	if err != nil || c.barrier {
		return c.barrier, err
	}
	active, err := openCompaction(q.tx, s, q)
	return active != nil, err
}

// A fallback run can arrive on either side of the handover to the agent.
func (q *sessionQueue) startedCompact(s *apppb.Session, id int64) (bool, error) {
	if entry := q.starting(); entry != nil {
		return entry.GetId() == id && entry.GetCommand().GetCompact() != nil, nil
	}
	if s.GetTurns() == 0 {
		return false, nil
	}
	r, _, err := loadTurn(q.tx, s.GetId(), turnID(s.GetTurns()))
	return r.GetCompactQueueId() == id, err
}
