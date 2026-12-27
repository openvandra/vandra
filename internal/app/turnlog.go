package app

import (
	"bytes"
	"context"
	"fmt"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const turnsPrefix = "turns/"

func turnsOf(session string) string { return turnsPrefix + session }

func turnID(n int64) string { return fmt.Sprintf("%016x", n) }

func loadTurn(tx state.Tx, session, id string) (*apppb.Turn, bool, error) {
	b, ok, err := tx.Get(turnsOf(session), id)
	if err != nil || !ok {
		return nil, false, err
	}
	r := &apppb.Turn{}
	return r, true, proto.Unmarshal(b, r)
}

func saveTurn(tx state.Tx, session string, r *apppb.Turn) error {
	b, err := proto.Marshal(r)
	if err != nil {
		return err
	}
	return tx.Put(turnsOf(session), r.GetId(), b)
}

// begin stores t's record, marking where in the transcript it starts.
func (a *App) begin(ctx context.Context, id string, t *turn) error {
	if err := a.publish(ctx, id, t); err != nil {
		return err
	}
	r := t.record
	epoch, head, segment := a.transcripts.turnHead(id)
	_, measure := as[IdleCompactor](t.agent)
	return a.srv.Update(ctx, func(tx state.Tx) error {
		r.Epoch, r.Start = epoch, head
		if measure {
			r.CompactStartByte = proto.Int64(segment.To)
			if t.ref.Native == "" && t.ref.ForkFrom != "" {
				// Until Bind, the indexed segment is the original's.
				r.CompactStartByte = proto.Int64(0)
			}
		}
		r.StartedMs, r.Unrecorded = time.Now().UnixMilli(), !t.woken
		if t.woken {
			start, err := wokenStart(tx, id, r, epoch, head)
			if err != nil {
				return err
			}
			r.Start = start
		}
		return t.saveRecord(tx, id)
	})
}

// wokenStart is where a turn the agent began on its own starts: where the
// turn before ended, as what the agent wrote since, such as the news that
// woke it, is this turn's; head if that is not known, or if a process
// outside the Node may have written since.
func wokenStart(tx state.Tx, id string, r *apppb.Turn, epoch []byte, head uint64) (uint64, error) {
	s, err := loadSession(tx, id)
	if err != nil || s.GetTurns() < 2 || s.GetElsewhere() != nil {
		return head, err
	}
	prev, ok, err := loadTurn(tx, id, turnID(s.GetTurns()-1))
	if err != nil || !ok || prev.End == nil || !bytes.Equal(prev.GetEpoch(), epoch) || prev.GetEnd() > head {
		return head, err
	}
	if r.CompactStartByte != nil && prev.CompactEndByte != nil && prev.GetCompactEndByte() <= r.GetCompactStartByte() {
		r.CompactStartByte = prev.CompactEndByte
	}
	return prev.GetEnd(), nil
}

// ended completes t's record. The transcript then stands at head under
// epoch; if the epoch changed since the turn started, start no longer
// locates anything, unless the transcript was empty then.
func ended(r *apppb.Turn, o *apppb.TurnOutcome, epoch []byte, head uint64) {
	r.CompactInstructions = ""
	r.EndedMs, r.Outcome = time.Now().UnixMilli(), o
	if r.GetUnconfirmedSteer() == 0 && (bytes.Equal(r.GetEpoch(), epoch) || r.GetStart() == 0) {
		r.Epoch, r.End = epoch, &head
	}
}

// finishTurn applies the outcome to the flow and reports it in the same
// transaction, including when a turn could not start or was abandoned.
func (a *App) finishTurn(tx state.Tx, s *apppb.Session, r *apppb.Turn) error {
	// Both an interrupted turn on restart and a lost acknowledgement
	// leave this receipt outstanding. Neither case is safe to replay.
	if id := r.GetUnconfirmedSteer(); id != 0 {
		q, err := loadQueue(tx, s.Id)
		if err != nil {
			return err
		}
		if err := q.settleTranslation(id, apppb.SentMessage_STATE_UNCONFIRMED); err != nil {
			return err
		}
	}
	if _, pooled, err := activePoolTurn(tx, s.GetId(), r.GetId()); err != nil {
		return err
	} else if pooled {
		if err := tx.Delete(sharePrivate, poolRunKey+s.GetId()); err != nil {
			return err
		}
	}
	if s.GetPromptFlow() && r.GetOutcome().GetStatus() != apppb.TurnStatus_TURN_STATUS_COMPLETED {
		if err := pauseFailedFlow(tx, s.GetId(), r.GetId()); err != nil {
			return err
		}
	}
	// A failed maintenance turn must not strand a message that arrived
	// while it ran. This also covers startup failure and lost execution
	// after a restart. Cancellation still owns its pause.
	if r.TriggerSource == apppb.TriggerSource_TRIGGER_SOURCE_NODE_THRESHOLD && s.State == apppb.SessionState_SESSION_STATE_IDLE && r.UnconfirmedSteer == 0 && !r.KeepQueuePaused && !a.stopPending(s.Id) {
		switch r.Outcome.GetStatus() {
		case apppb.TurnStatus_TURN_STATUS_FAILED, apppb.TurnStatus_TURN_STATUS_INTERRUPTED:
			q, err := loadQueue(tx, s.Id)
			if err != nil {
				return err
			}
			if !q.index.Paused && !q.index.WaitingForEarlierWork && len(q.index.Order) > 0 {
				if err := a.advanceQueue(q, s, apppb.StartReason_START_REASON_QUEUE); err != nil {
					return err
				}
			}
		}
	}
	if err := saveCompactHistory(tx, s, r); err != nil {
		return err
	}
	return a.turnEnded(tx, s, r)
}

// abandon ends the latest turn of s, which no agent is running any more,
// without knowing where it ended.
func (a *App) abandon(tx state.Tx, s *apppb.Session, o *apppb.TurnOutcome) error {
	if s.GetTurns() == 0 {
		return nil
	}
	r, ok, err := loadTurn(tx, s.GetId(), turnID(s.GetTurns()))
	if err != nil || !ok || r.GetOutcome() != nil {
		return err
	}
	if _, pooled, err := activePoolTurn(tx, s.GetId(), r.GetId()); err != nil {
		return err
	} else if pooled && o.GetStatus() == apppb.TurnStatus_TURN_STATUS_INTERRUPTED {
		o.Error = poolRecoveryPaused
	}
	if r.GetUnconfirmedSteer() != 0 {
		o.Error = ErrSteerUnconfirmed.Error()
		if err := a.finishQueue(tx, s, true, false); err != nil {
			return err
		}
	}
	r.CompactInstructions = ""
	r.EndedMs, r.Outcome = time.Now().UnixMilli(), o
	compactRecords(s, r, compactReading{})
	if err := saveTurn(tx, s.GetId(), r); err != nil {
		return err
	}
	return a.finishTurn(tx, s, r)
}

// turnName names a turn among all the Node's, as SessionRef.Turn.
func turnName(session, turn string) string { return session + "/" + turn }

// failStarting keeps a message whose queue entry was taken but could not run.
func (a *App) failStarting(tx state.Tx, s *apppb.Session, q *apppb.QueuedMessage, msg string) error {
	return a.failStartingOutcome(tx, s, q, outcome(apppb.TurnStatus_TURN_STATUS_FAILED, msg))
}

func (a *App) failStartingOutcome(tx state.Tx, s *apppb.Session, q *apppb.QueuedMessage, o *apppb.TurnOutcome) error {
	msg := o.GetError()
	stopped(s)
	s.CompactedBefore, s.LastCompacted = s.LastCompacted, false
	s.LastTurn = o
	if err := a.returnUnsent(tx, s.Id, true); err != nil {
		return err
	}
	if q.Translation != nil {
		return saveSession(tx, s)
	}
	queue, err := loadQueue(tx, s.Id)
	if err != nil {
		return err
	}
	if queue.starting() != nil {
		if err := queue.clearStarting(turnID(s.Turns + 1)); err != nil {
			return err
		}
	}
	if err := a.settleCarried(tx, s.GetId(), q.GetMessages(), apppb.TurnStatus_TURN_STATUS_FAILED, "", msg); err != nil {
		return err
	}
	s.Turns++
	epoch, head := a.transcripts.head(s.GetId())
	r := &apppb.Turn{Id: turnID(s.GetTurns()), Epoch: epoch, Start: head,
		Prompt: q.GetText(), Attachments: a.shown(s.GetId(), turnID(s.GetTurns()), q.GetAttachments()),
		Messages: q.GetMessages(), Guest: q.GetGuest(), SentId: q.GetSentId(), Sender: q.GetSender(), ViaToken: q.GetViaToken(), Watch: q.GetWatch(),
		StartReason: q.GetStartReason(), DecisionId: q.GetDecisionId(), Priority: q.GetPriority(), TriggerSource: q.GetTriggerSource(), KeepQueuePaused: q.GetKeepQueuePaused(), Unrecorded: true}
	if cmd := q.GetCommand().GetCompact(); cmd != nil {
		r.Compaction = true
		r.CompactQueueId = q.GetId()
		r.CompactThreshold = q.CompactThreshold
		r.BeforeTokens = q.CompactContext
		r.CompactInstructions = cmd.GetInstructions()
	}
	via, err := viaOf(tx, s)
	if err != nil {
		return err
	}
	r.Via = via
	if err := recordSent(tx, s.GetId(), q.GetSender(), q.GetSentId(), apppb.SentMessage_STATE_STARTED, r.GetId()); err != nil {
		return err
	}
	ended(r, s.GetLastTurn(), epoch, head)
	compactRecords(s, r, compactReading{})
	if err := saveTurn(tx, s.GetId(), r); err != nil {
		return err
	}
	if err := a.finishTurn(tx, s, r); err != nil {
		return err
	}
	return saveSession(tx, s)
}
