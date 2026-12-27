package app

import (
	"context"
	"slices"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// submit accepts a message or command under the session transaction.
// A submission cannot pass any waiting compaction.
func (a *App) submit(tx state.Tx, s *apppb.Session, m *apppb.QueuedMessage, ahead bool) (bool, error) {
	// New work for an archived session would list it again unasked: the
	// person's own takes it back first (writeIn).
	if err := refuseArchived(s); err != nil {
		return false, err
	}
	if err := a.mayRun(tx, s, useOf(m)); err != nil {
		return false, err
	}
	if m.ViaToken != nil {
		m.TriggerSource = apppb.TriggerSource_TRIGGER_SOURCE_TOKEN
	} else if m.Sender != "" || m.Guest != nil {
		m.TriggerSource = apppb.TriggerSource_TRIGGER_SOURCE_USER
	}
	if err := a.admitSession(tx, s); err != nil {
		// A full Node keeps the message until a session ends.
		if nodeFull(err) {
			return a.waitForSlot(tx, s, m, ahead)
		}
		return false, err
	}
	q, err := loadQueue(tx, s.GetId())
	if err != nil {
		return false, err
	}
	idle := s.GetState() == apppb.SessionState_SESSION_STATE_IDLE
	choice, err := q.choose(s, m)
	if err != nil {
		return false, err
	}
	ahead = ahead && !choice.barrier
	if q.index.WaitingForEarlierWork {
		// Queued behind what waits for earlier work, in order.
		took := a.takeRetry(s, m)
		return took, q.add(m, false, ahead, a.queueRoom())
	}
	if idle && q.index.WaitingForSlot && !q.index.Paused && !choice.barrier {
		// A slot freed before the retry: what waited for it starts first.
		a.takeRetry(s, m)
		if err := q.add(m, false, ahead, a.queueRoom()); err != nil {
			return false, err
		}
		if err := a.advanceQueue(q, s, apppb.StartReason_START_REASON_QUEUE); err != nil {
			return false, err
		}
		return true, nil
	}
	start := idle
	if idle && len(q.index.Order) > 0 && choice.barrier {
		start = choice.urgent && choice.next.Id == 0
		if start {
			m.Id = q.index.Last + 1
			if err := q.promote(s, m, apppb.StartReason_START_REASON_DIRECT); err != nil {
				return false, err
			}
		} else if err := a.dispatchChoice(q, s, choice, apppb.StartReason_START_REASON_IDLE_COMPACT); err != nil {
			return false, err
		}
	}
	// A message goes on in place of a failed turn's pending resume.
	took := a.takeRetry(s, m)
	if err := q.add(m, start, ahead, a.queueRoom()); err != nil {
		return false, err
	}
	if start {
		a.started(s)
	}
	return idle || took, nil
}

// started marks s busy with its starting entry, before the Node hands it
// to the agent.
func (a *App) started(s *apppb.Session) {
	s.State = apppb.SessionState_SESSION_STATE_RUNNING
	s.ActiveMs = time.Now().UnixMilli()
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
	if err := a.unqueue(c.Tx, m, &result, c.Peer); err != nil {
		return err
	}
	return setCallResult(c, mustMarshal(&result))
}

func (a *App) unqueue(tx state.Tx, m *apppb.Unqueue, result *apppb.UnqueueResult, peer keywire.Peer) error {
	owner := device(peer)
	s, err := loadSession(tx, m.GetSessionId())
	if err != nil {
		return err
	}
	// Running what an archived session queued lists it again: the
	// person's to do on a device, as writing in it is; anyone else must
	// unarchive it first, which takes more than running its queue.
	if m.GetRun() && s.GetUnlisted() {
		if !owner {
			return refuseArchived(s)
		}
		if err := a.unarchive(tx, &apppb.UnarchiveSession{SessionId: s.GetId()}); err != nil {
			return err
		}
		if s, err = loadSession(tx, s.GetId()); err != nil {
			return err
		}
	}
	q, err := loadQueue(tx, s.GetId())
	if err != nil {
		return err
	}
	if !m.Run {
		q, err = a.restoreForRemoval(q, s, m.Id)
		if err != nil {
			return err
		}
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
	flow := q.flowEntry(e.Id)
	if flow && !owner {
		return forbidden()
	}
	if m.Decision != nil && (!m.Run || !e.FlowStep) {
		return invalid("a decision requires a paused flow step")
	}
	if flow && m.Run {
		next := nextFlowStep(q.index.Flow)
		if next.GetEntry() != e.Id {
			return invalid("run the preceding flow steps first")
		}
		// A pending resume would run after the new step, and cancellation
		// would drop that resume instead of stopping the running step.
		if s.GetRetry() != nil {
			return &state.Rejection{Code: "busy", Message: "wait for or cancel the pending retry before continuing this flow"}
		}
		if next.PauseBefore && s.State != apppb.SessionState_SESSION_STATE_IDLE {
			return &state.Rejection{Code: "busy", Message: "wait for the current turn before continuing this flow"}
		}
		if m.Decision != nil {
			if err := checkFlowDecision(next, e.Text, m.Decision); err != nil {
				return err
			}
			answer := "\n\n" + m.Decision.Text
			if q.held()+int64(len(answer)) > a.queueRoom().bytes {
				return &state.Rejection{Code: "busy", Message: "the queue is full"}
			}
			q.index.Bytes += int64(len(answer))
			e.Text += answer
		}
		// Admission or earlier work can put the approved entry back in
		// the queue. Its next dispatch must not ask for the answer again.
		next.PauseBefore = false
	}
	if !m.GetRun() {
		// Dropped: an ask it carried will not be answered.
		if err := a.settleCarried(tx, s.GetId(), e.GetMessages(), apppb.TurnStatus_TURN_STATUS_CANCELLED, "", ""); err != nil {
			return err
		}
		return q.remove(e)
	}
	held := stoppedDraft(e)
	if m.OriginalAttempt != "" {
		if !owner && !ownsGuest(e.Guest, peer) {
			return forbidden()
		}
		if !held || !originalOnly(q.index.Translation) || e.Translation.Attempt != m.OriginalAttempt {
			return &state.Rejection{Code: "conflict", Message: "the untranslated draft changed"}
		}
		q.acceptOriginal(e)
	} else if held {
		if originalOnly(q.index.Translation) {
			return invalid("choose Send original for this draft")
		}
		e.Translation, err = q.newDraft(s, e.Text)
		if err != nil {
			return err
		}
	}
	// The entry lives outside the index. Save its release even if a busy
	// turn or compaction defers dispatch without changing the queue order.
	if held {
		if err := q.put(e); err != nil {
			return err
		}
	}
	idle := s.GetState() == apppb.SessionState_SESSION_STATE_IDLE
	c, err := q.choose(s, e)
	if err != nil {
		return err
	}
	i := slices.Index(q.index.Order, e.Id)
	if c.crosses && !owner {
		result.Deferred = true
		result.Reason = "compaction_order"
		result.OriginalPosition = uint32(i + 1)
		if idle && c.next.GetCommand().GetCompact() != nil {
			if err := a.dispatchChoice(q, s, c, apppb.StartReason_START_REASON_IDLE_COMPACT); err != nil {
				return err
			}
			if q.starting() != nil {
				if err := saveSession(tx, s); err != nil {
					return err
				}
			}
		}
		result.Position = uint32(slices.Index(q.index.Order, e.Id) + 1)
		return nil
	}
	if !idle {
		active, err := openCompaction(tx, s, q)
		if err != nil {
			return err
		}
		if active == nil && !c.crosses && e.DecisionId == "" && !flow && a.steerable(s, e) {
			return a.steer(q, s, e)
		}
		if active != nil {
			result.Deferred = true
			result.Reason = "compaction_running"
			result.OriginalPosition = uint32(i + 1)
			result.Position = uint32(i + 1)
			return nil
		}
	}
	if c.crosses {
		if err := q.decision(s, e, "run", "owner_override"); err != nil {
			return err
		}
	} else if c.urgent && idle {
		if err := q.promote(s, e, apppb.StartReason_START_REASON_RUN); err != nil {
			return err
		}
	}
	if idle {
		return a.runQueuedEntry(q, s, e)
	}
	if i == 0 && c.crosses {
		return q.put(e)
	}
	if i == 0 || c.urgent && !c.crosses {
		return nil
	}
	if err := q.put(e); err != nil {
		return err
	}
	copy(q.index.Order[1:i+1], q.index.Order[:i])
	q.index.Order[0] = e.Id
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
		if nodeFull(err) {
			return a.runWhenAdmitted(q, s, e)
		}
		return err
	}
	return saveSession(q.tx, s)
}

// runWhenAdmitted puts e first in q, to start once the Node has room.
func (a *App) runWhenAdmitted(q *sessionQueue, s *apppb.Session, e *apppb.QueuedMessage) error {
	// The pause is lifted so e can start; a compaction keeps it for what
	// follows, as it would run at once. e may also carry the owner's
	// decision to pass a compaction.
	e.KeepQueuePaused = (q.index.Paused || e.GetKeepQueuePaused()) && e.GetCommand().GetCompact() != nil
	if err := q.put(e); err != nil {
		return err
	}
	q.index.Order = slices.DeleteFunc(q.index.Order, func(id int64) bool { return id == e.GetId() })
	q.index.Order = slices.Insert(q.index.Order, 0, e.GetId())
	q.index.Paused, q.index.WaitingForSlot = false, true
	a.scheduleRetry(s.GetId(), time.Now().Add(time.Second))
	return q.save()
}
