package app

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

// steerWait bounds how long a message waits for the running turn to take
// it, as while the agent is still being handed the turn's prompt.
const steerWait = 10 * time.Second

// Steerer is an Agent that gives a running turn more of the user's words,
// which the agent takes between its steps without stopping the turn.
type Steerer interface {
	// Steer gives prompt to the turn of s the agent runs now; ErrNoTurn if
	// it definitely did not accept it. Other errors are ambiguous.
	Steer(ctx context.Context, s SessionRef, prompt Prompt) error
}

// steerable says whether m may go into s's running turn rather than wait
// for it to end: a message, of no other session, to an agent that steers.
func (a *App) steerable(s *apppb.Session, m *apppb.QueuedMessage) bool {
	_, ok := as[Steerer](a.agent(s.GetAgent()))
	running := s.GetState() == apppb.SessionState_SESSION_STATE_RUNNING
	// A scheduled flow prompt must get its own turn and account check.
	return ok && running && !m.GetFlowStep() && m.GetCommand() == nil && m.GetWatch() == nil && len(m.GetMessages()) == 0
}

// steer takes m from q, where it is queued or new, for s's running turn.
func (a *App) steer(q *sessionQueue, s *apppb.Session, m *apppb.QueuedMessage) error {
	// A queued entry moves its bytes and its place; a new one adds both.
	if m.GetId() == 0 && q.full(m, a.queueRoom()) {
		return &state.Rejection{Code: "busy", Message: "too many messages are on their way to the turn"}
	}
	at := 0
	if m.Id != 0 {
		at = slices.Index(q.index.Order, m.Id)
	}
	m.SteerAfter = slices.Clone(q.index.Order[:at])
	if m.GetId() == 0 {
		q.index.Last++
		m.Id = q.index.GetLast()
	} else {
		q.unlink(m)
		if err := q.tx.Delete(queueCollection(q.session), turnID(m.GetId())); err != nil {
			return err
		}
	}
	q.index.Steering = append(q.index.Steering, m)
	q.sent(m.GetSender(), m.GetSentId(), apppb.SentMessage_STATE_QUEUED, "")
	a.touch(s.GetId())
	return q.save()
}

var ErrSteerUnconfirmed = errors.New("steering delivery unconfirmed, queue paused. Check the transcript before resending")

// takeSteering reserves one message. The caller starts delivery only after
// the unconfirmed receipt and removal from the runnable queue commit.
func (a *App) takeSteering(tx state.Tx, id string, t *turn) (func(bool), error) {
	q, err := loadQueue(tx, id)
	if err != nil || len(q.index.GetSteering()) == 0 {
		return nil, err
	}
	if staleDraft(q, q.index.Steering[0]) {
		s, err := loadSession(tx, id)
		if err != nil {
			return nil, err
		}
		return nil, a.changeTranslation(q, s, q.index.Translation)
	}
	if a.awaitText(t.ctx, q, q.index.Steering[0]) {
		return nil, nil
	}
	room := true
	if entry := q.index.Steering[0]; entry.Translation != nil {
		room, err = q.pendingRoom(a.queueRoom(), entry)
		if err != nil {
			return nil, err
		}
	}
	a.mu.Lock()
	if t.steeringClosed || t.steeringDone != nil {
		t.steeringPending = true
		a.mu.Unlock()
		return nil, nil
	}
	// An in-flight acknowledgement may free the last slot. Register its
	// waiter above even when this entry does not fit yet.
	if !room || t.record.GetUnconfirmedSteer() != 0 {
		a.mu.Unlock()
		return nil, nil
	}
	done := make(chan struct{})
	t.steeringPending = len(q.index.Steering) > 1
	t.submitted.Store(true)
	delivery, cancel := context.WithCancel(t.ctx)
	t.steeringDone, t.steeringCancel = done, cancel
	a.mu.Unlock()
	finish := func() {
		cancel()
		a.mu.Lock()
		t.steeringDone, t.steeringCancel = nil, nil
		more := t.steeringPending && !t.steeringClosed && t.record.GetUnconfirmedSteer() == 0
		close(done)
		a.mu.Unlock()
		if more {
			a.touch(id)
		}
	}
	m := q.index.Steering[0]
	sent := translatedEntry(m)
	if err := q.handOver(m, t.record.Id, true); err != nil {
		finish()
		return nil, err
	}
	q.index.Steering = q.index.Steering[1:]
	q.sent(m.Sender, m.SentId, apppb.SentMessage_STATE_UNCONFIRMED, t.record.Id)
	if err := q.save(); err != nil {
		finish()
		return nil, err
	}
	r := t.record
	before := r.TokenSteers
	r.UnconfirmedSteer = m.Id
	if v := m.GetViaToken(); v != nil && len(before) < maxTokenSteers {
		r.TokenSteers = append(before, &apppb.TokenSteer{Text: m.Text, ViaToken: v})
	}
	after := func(committed bool) {
		if !committed {
			r.UnconfirmedSteer, r.TokenSteers = 0, before
			finish()
			return
		}
		a.turns.Go(func() {
			a.giveSteering(delivery, id, t, m, sent)
			finish()
		})
	}
	return after, t.saveRecord(tx, id)
}

func (a *App) finishSteering(t *turn) {
	a.mu.Lock()
	t.steeringClosed = true
	done, cancel := t.steeringDone, t.steeringCancel
	a.mu.Unlock()
	if done != nil {
		cancel()
		<-done
	}
}

// maxTokenSteers bounds the token-sent messages a turn's record keeps.
const maxTokenSteers = 64

func (a *App) giveSteering(ctx context.Context, id string, t *turn, m, sent *apppb.QueuedMessage) {
	files, err := a.up().files(sent.GetText(), sent.GetAttachments())
	if err == nil {
		err = a.steerInto(ctx, t, Prompt{Text: sent.Text, Files: placed(t.agent, files)})
		if err != nil && err != ErrNoTurn {
			t.cancel(ErrSteerUnconfirmed)
			t.failSteering()
			return
		}
	}
	accepted := err == nil
	end, cancel := context.WithTimeout(context.WithoutCancel(ctx), endTimeout)
	defer cancel()
	err = a.srv.Update(end, func(tx state.Tx) error {
		q, err := loadQueue(tx, id)
		if err != nil {
			return err
		}
		t.record.UnconfirmedSteer = 0
		if err := t.saveRecord(tx, id); err != nil {
			return err
		}
		status := apppb.SentMessage_STATE_STEERED
		if !accepted {
			status = apppb.SentMessage_STATE_QUEUED
		}
		if err := q.settleTranslation(m.Id, status); err != nil {
			return err
		}
		if !accepted {
			a.mu.Lock()
			// Once delivery has failed, later steers must wait behind this
			// one even if the turn has not begun closing yet. Restore the
			// entire batch in the turn-end transaction.
			t.steeringClosed = true
			t.steeringPending = false
			a.mu.Unlock()
			// The settings may have changed while the agent was deciding.
			a.rebindDraft(q, m)
			q.index.Steering = append([]*apppb.QueuedMessage{m}, q.index.Steering...)
			q.sent(m.Sender, m.SentId, apppb.SentMessage_STATE_QUEUED, "")
			return q.save()
		}
		q.sent(m.Sender, m.SentId, apppb.SentMessage_STATE_STEERED, t.record.Id)
		return q.save()
	})
	if err != nil {
		t.record.UnconfirmedSteer = m.Id
		slog.Warn("could not record steering acknowledgement")
		t.cancel(ErrSteerUnconfirmed)
		t.failSteering()
	}
}

// steerInto gives t's agent prompt, waiting a little for a turn that has
// not reached the agent yet.
func (a *App) steerInto(ctx context.Context, t *turn, prompt Prompt) error {
	ctx, cancel := context.WithTimeout(ctx, steerWait)
	defer cancel()
	for {
		if ctx.Err() != nil {
			return ErrNoTurn
		}
		a.mu.Lock()
		session := t.ref
		a.mu.Unlock()
		err := t.agent.(Steerer).Steer(ctx, session, prompt)
		if err != ErrNoTurn || ctx.Err() != nil || !a.isActive(t) {
			return err
		}
		select {
		case <-ctx.Done():
			return ErrNoTurn
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (a *App) isActive(t *turn) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, at := range a.active {
		if at == t {
			return true
		}
	}
	return false
}

// Restore relative to surviving predecessors, including when a later
// normal compaction has become the head during the handoff.
func (q *sessionQueue) restore(back []*apppb.QueuedMessage) error {
	for _, m := range slices.Backward(back) {
		at := 0
		for i, id := range q.index.Order {
			if slices.Contains(m.SteerAfter, id) {
				at = i + 1
			}
		}
		m.SteerAfter = nil
		if err := q.put(m); err != nil {
			return err
		}
		q.sent(m.Sender, m.SentId, apppb.SentMessage_STATE_QUEUED, "")
		q.index.Order = slices.Insert(q.index.Order, at, m.Id)
		q.index.Bytes += queuedBytes(m)
	}
	return q.save()
}

func (a *App) returnUnsent(tx state.Tx, id string, interrupted bool) error {
	q, err := loadQueue(tx, id)
	if err != nil {
		return err
	}
	back := q.index.Steering
	if start := q.starting(); start.GetTranslation() != nil {
		back = append([]*apppb.QueuedMessage{start}, back...)
		q.index.Starting = nil
		q.index.WaitingForMemory = false
	}
	if len(back) == 0 {
		return nil
	}
	for _, entry := range back {
		if entry.Translation != nil && (interrupted || entry.Translation.Failed) {
			a.cancelTranslation(entry)
			entry.Translation = heldDraft(q.index.Translation)
			q.index.Paused = true
		}
	}
	q.index.Steering = nil
	q.withSession = true
	return q.restore(back)
}
