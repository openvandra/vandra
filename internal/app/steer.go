package app

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
)

// steerWait bounds how long a message waits for the running turn to take
// it, as while the agent is still being handed the turn's prompt.
const steerWait = 10 * time.Second

// Steerer is an Agent that gives a running turn more of the user's words,
// which the agent takes between its steps without stopping the turn.
type Steerer interface {
	// Steer gives prompt to the turn of s the agent runs now; ErrNoTurn if
	// it runs none that can take it.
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

// takeSteering hands what waits for t, the running turn of session id, to
// its agent.
func (a *App) takeSteering(tx state.Tx, id string, t *turn) error {
	q, err := loadQueue(tx, id)
	if err != nil || len(q.index.GetSteering()) == 0 {
		return err
	}
	a.mu.Lock()
	if t.steeringClosed || t.steeringDone != nil {
		a.mu.Unlock()
		return nil
	}
	done := make(chan struct{})
	if t.pool != nil {
		// A steer may already be executing when the original call returns.
		t.submitted.Store(true)
	}
	delivery, cancel := context.WithCancel(t.ctx)
	t.steeringDone, t.steeringCancel = done, cancel
	a.mu.Unlock()
	finish := func() {
		cancel()
		a.mu.Lock()
		t.steeringDone, t.steeringCancel = nil, nil
		close(done)
		a.mu.Unlock()
	}
	given := q.index.GetSteering()
	q.index.Steering = nil
	for _, m := range given {
		q.sent(m.GetSender(), m.GetSentId(), apppb.SentMessage_STATE_STEERED, t.record.GetId())
	}
	if err := q.save(); err != nil {
		finish()
		return err
	}
	if err := a.noteTokenSteers(tx, id, t, given); err != nil {
		finish()
		return err
	}
	a.turns.Go(func() {
		a.giveSteering(delivery, id, t, given)
		finish()
		a.touch(id)
	})
	return nil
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

// noteTokenSteers keeps on t's record which of given came with a token,
// for people to see; the agent is given them as any other.
func (a *App) noteTokenSteers(tx state.Tx, id string, t *turn, given []*apppb.QueuedMessage) error {
	r := t.record
	before := r.TokenSteers
	for _, m := range given {
		if v := m.GetViaToken(); v != nil && len(r.TokenSteers) < maxTokenSteers {
			r.TokenSteers = append(r.TokenSteers, &apppb.TokenSteer{Text: m.GetText(), ViaToken: v})
		}
	}
	if len(r.TokenSteers) == len(before) {
		return nil
	}
	if err := saveTurn(tx, id, r); err != nil {
		r.TokenSteers = before
		return err
	}
	return nil
}

// maxTokenSteers bounds the token-sent messages a turn's record keeps.
const maxTokenSteers = 64

// giveSteering gives each of given to t's agent in order, putting those it
// will not take back first in the queue.
func (a *App) giveSteering(ctx context.Context, id string, t *turn, given []*apppb.QueuedMessage) {
	for i, m := range given {
		files, err := a.up().files(m.GetText(), m.GetAttachments())
		if err == nil {
			err = a.steerInto(ctx, t, Prompt{Text: m.GetText(), Files: placed(t.agent, files)})
		}
		if err == nil {
			continue
		}
		if !errors.Is(err, ErrNoTurn) && ctx.Err() == nil {
			slog.Warn("a message was not given to the running turn", "error", err)
		}
		a.unsteer(ctx, id, given[i:])
		return
	}
}

// steerInto gives t's agent prompt, waiting a little for a turn that has
// not reached the agent yet.
func (a *App) steerInto(ctx context.Context, t *turn, prompt Prompt) error {
	deadline := time.Now().Add(steerWait)
	for {
		a.mu.Lock()
		session := t.ref
		a.mu.Unlock()
		err := t.agent.(Steerer).Steer(ctx, session, prompt)
		if !errors.Is(err, ErrNoTurn) || ctx.Err() != nil || time.Now().After(deadline) || !a.isActive(t) {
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

// unsteer puts back first in the queue what a turn did not take.
func (a *App) unsteer(ctx context.Context, id string, back []*apppb.QueuedMessage) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), endTimeout)
	defer cancel()
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		q, err := loadQueue(tx, id)
		if err != nil {
			return err
		}
		return q.restore(back)
	})
	if err != nil {
		slog.Warn("a message for the running turn was lost", "error", err)
		return
	}
	// Whatever ended the turn may have found the queue without them.
	a.touch(id)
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

// unsteerAll puts back first in session id's queue what waits for a
// turn that ended before taking it.
func unsteerAll(tx state.Tx, id string) error {
	q, err := loadQueue(tx, id)
	back := q.index.GetSteering()
	if err != nil || len(back) == 0 {
		return err
	}
	q.index.Steering = nil
	q.withSession = true
	return q.restore(back)
}
