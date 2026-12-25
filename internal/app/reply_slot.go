package app

import (
	"errors"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

func admissionFull(err error) bool {
	var r *state.Rejection
	return errors.As(err, &r) && (r.Code == "node_active_limit" || r.Code == "child_limit")
}

// nodeFull says err is the Node having as many sessions active as it can.
func nodeFull(err error) bool {
	var r *state.Rejection
	return errors.As(err, &r) && r.Code == "node_active_limit"
}

// waitForSlot keeps m in s's queue while starting it would exceed the
// Node's capacity: any message waits so, for a session to end, and a
// reply or notice also for its parent to have room. The retry scheduler
// starts the queue once it is admitted.
func (a *App) waitForSlot(tx state.Tx, s *apppb.Session, m *apppb.QueuedMessage, ahead bool) (bool, error) {
	q, err := loadQueue(tx, s.Id)
	if err != nil {
		return false, err
	}
	c, err := q.choose(s, m)
	if err != nil {
		return false, err
	}
	// Nothing goes ahead of a compaction it may not pass.
	ahead = ahead && !c.barrier
	if q.index.Paused && !c.barrier && s.GetState() == apppb.SessionState_SESSION_STATE_IDLE {
		// With room, m would start before the paused entries and then
		// resume them; waiting, it goes first and starts them the same.
		ahead, q.index.Paused = true, false
	}
	changed := a.takeRetry(s, m)
	q.index.WaitingForSlot = true
	if err := q.add(m, false, ahead, a.queueRoom()); err != nil {
		return false, err
	}
	a.scheduleRetry(s.Id, time.Now().Add(time.Second))
	return changed, nil
}

func (a *App) resumeReplies(tx state.Tx, s *apppb.Session) error {
	if s.Elsewhere != nil || s.GetUnlisted() {
		return nil
	}
	q, err := loadQueue(tx, s.Id)
	if err == nil && sessionRunning(s.State) {
		if q.index.WaitingForMemory {
			a.touch(s.Id)
		}
		return nil
	}
	if err != nil || !q.index.WaitingForSlot {
		return err
	}
	if err := a.admitSession(tx, s); err != nil {
		if admissionFull(err) {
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
