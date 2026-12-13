package app

import (
	"slices"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
)

func (q *sessionQueue) head() (*apppb.QueuedMessage, error) {
	if len(q.index.Order) == 0 {
		return nil, nil
	}
	return q.entry(q.index.Order[0])
}

// insertFirst keeps a head compaction ahead even when steering falls back.
func (q *sessionQueue) insertFirst(ids ...int64) error {
	head, err := q.head()
	if err != nil {
		return err
	}
	at := 0
	if head.GetCommand().GetCompact() != nil {
		at++
	}
	q.index.Order = slices.Insert(q.index.Order, at, ids...)
	return nil
}

func (a *App) startEntry(q *sessionQueue, s *apppb.Session, m *apppb.QueuedMessage, reason apppb.StartReason) error {
	m.StartReason = reason
	if err := q.start(m); err != nil {
		return err
	}
	a.started(s, m)
	return nil
}

// Only ordinary completion drains the queue. An idle or cancelled session
// may take just its head compaction, in the same transaction.
func (a *App) advance(tx state.Tx, s *apppb.Session, reason apppb.StartReason) error {
	q, err := loadQueue(tx, s.GetId())
	if err != nil {
		return err
	}
	return a.advanceQueue(q, s, reason)
}

func (a *App) advanceQueue(q *sessionQueue, s *apppb.Session, reason apppb.StartReason) error {
	head, err := q.head()
	if err != nil || head == nil {
		return err
	}
	if reason != apppb.StartReason_START_REASON_QUEUE && head.GetCommand().GetCompact() == nil {
		return nil
	}
	return a.startEntry(q, s, head, reason)
}

func keepQueuePaused(s *apppb.Session, entry *apppb.QueuedMessage) bool {
	if entry.GetCommand().GetCompact() == nil {
		return false
	}
	r := entry.GetStartReason()
	return s.GetQueuePaused() || r == apppb.StartReason_START_REASON_CANCEL_COMPACT || r == apppb.StartReason_START_REASON_IDLE_COMPACT
}

// A steer can bypass the queue entirely, including while the agent is
// being handed a compaction.
func (q *sessionQueue) compactFirst(s *apppb.Session) (bool, error) {
	head, err := q.head()
	if err != nil {
		return false, err
	}
	if head.GetCommand().GetCompact() != nil {
		return true, nil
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
