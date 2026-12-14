package app

import (
	"errors"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
)

func noActiveSlot(err error) bool {
	var r *state.Rejection
	return errors.As(err, &r) && r.Code == "node_active_limit"
}

// A settled reply already belongs to the asker. Keep it in the bounded
// queue if dispatch would exceed the Node limit. The retry scheduler
// coalesces further replies and reconstructs the wake from the queue.
func (a *App) deferReply(tx state.Tx, s *apppb.Session, m *apppb.QueuedMessage) (bool, error) {
	q, err := loadQueue(tx, s.Id)
	if err != nil {
		return false, err
	}
	changed := a.takeRetry(s, m)
	q.index.WaitingForSlot = true
	if err := q.add(m, false, false); err != nil {
		return false, err
	}
	a.scheduleRetry(s.Id, time.Now().Add(time.Second))
	return changed, nil
}

func (a *App) resumeReplies(tx state.Tx, s *apppb.Session) error {
	if s.Unlisted || s.Elsewhere != nil || sessionRunning(s.State) {
		return nil
	}
	q, err := loadQueue(tx, s.Id)
	if err != nil || !q.index.WaitingForSlot {
		return err
	}
	if err := a.activeSlot(tx, s.Id, false); err != nil {
		if noActiveSlot(err) {
			a.scheduleRetry(s.Id, time.Now().Add(time.Second))
			return nil
		}
		return err
	}
	if err := a.advanceQueue(q, s, apppb.StartReason_START_REASON_QUEUE); err != nil {
		return err
	}
	return saveSession(tx, s)
}
