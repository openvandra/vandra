package app

import (
	"context"
	"slices"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	// maxQueued and maxQueuedBytes bound a session's queue.
	maxQueued      = 16
	maxQueuedBytes = 256 << 10
)

// submit accepts a message or command under the session transaction.
// A paused queue yields to new submissions unless a compaction is first.
func (a *App) submit(tx state.Tx, s *apppb.Session, m *apppb.QueuedMessage, ahead bool) (bool, error) {
	if err := a.mayRun(tx, s, useOf(m)); err != nil {
		return false, err
	}
	q, err := loadQueue(tx, s.GetId())
	if err != nil {
		return false, err
	}
	idle := s.GetState() == apppb.SessionState_SESSION_STATE_IDLE
	if idle {
		if err := a.advanceQueue(q, s, apppb.StartReason_START_REASON_IDLE_COMPACT); err != nil {
			return false, err
		}
	}
	start := s.GetState() == apppb.SessionState_SESSION_STATE_IDLE
	// A message goes on in place of a failed turn's pending resume.
	took := a.takeRetry(s, m)
	if err := q.add(m, start, ahead); err != nil {
		return false, err
	}
	if start {
		a.started(s, m)
	}
	return idle || took, nil
}

// started marks s busy with its starting entry, before the Node hands it
// to the agent.
func (a *App) started(s *apppb.Session, entry *apppb.QueuedMessage) {
	if entry.GetCommand().GetCompact() == nil {
		s.QueuePaused = false
	}
	s.State = apppb.SessionState_SESSION_STATE_RUNNING
	s.ActiveMs = time.Now().UnixMilli()
	// Asking a turn of an archived session lists it again.
	s.Unlisted = false
	a.touch(s.GetId())
}

func (a *App) unqueueCmd(_ context.Context, c state.Call) error {
	var m apppb.Unqueue
	if proto.Unmarshal(c.Payload, &m) != nil {
		return invalid("malformed payload")
	}
	return a.unqueueCall(c, &m)
}

func (a *App) unqueueCall(c state.Call, m *apppb.Unqueue) error {
	var result apppb.UnqueueResult
	if err := a.unqueue(c.Tx, m, &result); err != nil {
		return err
	}
	return setCallResult(c, mustMarshal(&result))
}

func (a *App) unqueue(tx state.Tx, m *apppb.Unqueue, result *apppb.UnqueueResult) error {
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
		if m.GetRun() && m.GetId() > 0 {
			started, err := q.startedCompact(s, m.GetId())
			if err != nil {
				return err
			}
			if started {
				result.AlreadyStarted = true
				return nil
			}
		}
		return &state.Rejection{Code: "not_found", Message: "no such queued message"}
	}
	if !m.GetRun() {
		// Dropped: an ask it carried will not be answered.
		if err := a.settleCarried(tx, s.GetId(), e.GetMessages(), apppb.TurnStatus_TURN_STATUS_CANCELLED, "", ""); err != nil {
			return err
		}
		return q.remove(e)
	}
	idle := s.GetState() == apppb.SessionState_SESSION_STATE_IDLE
	head, err := q.head()
	if err != nil {
		return err
	}
	first := head.GetCommand().GetCompact() != nil
	if first && e.Id != head.Id {
		if idle {
			if err := a.startEntry(q, s, head, apppb.StartReason_START_REASON_IDLE_COMPACT); err != nil {
				return err
			}
			if err := saveSession(tx, s); err != nil {
				return err
			}
		}
		result.Deferred = true
	} else if !idle {
		if first {
			return nil
		}
		active, err := openCompaction(tx, s, q)
		if err != nil {
			return err
		}
		if active == nil && a.steerable(s, e) {
			return a.steer(q, s, e)
		}
		result.Deferred = active != nil
	} else {
		return a.runQueuedEntry(q, s, e)
	}
	// Move only the requested entry, retaining every other relative position.
	at := 0
	if first && !idle {
		at = 1
	}
	if result.Deferred {
		result.Position = uint32(at + 1)
	}
	i := slices.Index(q.index.Order, e.Id)
	copy(q.index.Order[at+1:i+1], q.index.Order[at:i])
	q.index.Order[at] = e.Id
	return q.save()
}

func (a *App) runQueuedEntry(q *sessionQueue, s *apppb.Session, e *apppb.QueuedMessage) error {
	if a.agent(s.GetAgent()) == nil {
		return &state.Rejection{Code: "unavailable", Message: "agent " + s.GetAgent() + " is not available on this Node"}
	}
	if c := e.GetCommand().GetCompact(); c != nil {
		if err := compactCapability(s, a.agent(s.GetAgent()), c.GetInstructions()); err != nil {
			return err
		}
	}
	if err := a.startEntry(q, s, e, apppb.StartReason_START_REASON_RUN); err != nil {
		return err
	}
	return saveSession(q.tx, s)
}
