package app

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// Holder is an agent that refuses a turn with ErrEarlierWork while a
// process an earlier Node left carries work, and can say so before the
// turn starts. A message it would refuse stays first in its session's
// queue, with all queued behind it, and the session idle, so that what
// the process does meanwhile is followed as any turn it begins on its
// own; it starts once the agent says otherwise.
type Holder interface {
	// Held says whether a turn of s, given as a turn would be, would be
	// refused for earlier work if it started now.
	Held(ctx context.Context, s SessionRef) (bool, error)
}

// Settler is a Holder that says when what holds a session may have
// ended. A queue held by one waits for that, however long the work
// takes; one held by a Holder that is not a Settler is asked again every
// earlierPoll, and left failed and paused after earlierWait, as nothing
// else would end its wait.
type Settler interface {
	// Settles has the agent call settled with a session's id once the
	// process an earlier Node left it ends or is known done with its work,
	// and with "" where it cannot say which, as when it starts again;
	// settled does not block.
	Settles(settled func(id string))
}

const (
	// Bounds for a queue held by an agent that does not say when the
	// work holding it settles.
	earlierWait = 2 * time.Minute
	earlierPoll = time.Second
	// holdsAsk bounds asking an agent whether earlier work holds a
	// session, which the store waits on.
	holdsAsk = 2 * time.Second
)

// earlierSettled has the queue of session id held for earlier work, or
// with id "", every such queue, looked at again.
func (a *App) earlierSettled(id string) {
	a.mu.Lock()
	var due []string
	for s := range a.earlierSince {
		if id == "" || s == id {
			due = append(due, s)
		}
	}
	a.mu.Unlock()
	for _, s := range due {
		a.scheduleRetry(s, time.Now())
	}
}

// holdsFor asks agent whether earlier work holds a turn of s starting
// now. One it cannot answer is not held: the turn then learns it, and
// waits within a bound.
func (a *App) holdsFor(tx state.Tx, s *apppb.Session, agent Agent) (bool, error) {
	h, ok := as[Holder](agent)
	if !ok {
		return false, nil
	}
	provider, gone, err := a.provider(tx, s)
	if err != nil || gone {
		return false, err
	}
	r := ref(s)
	r.Provider = provider
	a.bridgeEffort(s.GetAgent(), &r)
	runAt(agent, &r)
	ctx, cancel := context.WithTimeout(context.Background(), holdsAsk)
	defer cancel()
	held, err := h.Held(ctx, r)
	if err != nil {
		slog.Warn("asking whether earlier work holds a session", "session", s.GetId(), "err", err)
		return false, nil
	}
	return held, nil
}

// holdStarting puts m, the entry s was about to start, back first in q,
// which then waits for the earlier work that holds it, s idle meanwhile.
func (a *App) holdStarting(q *sessionQueue, s *apppb.Session, m *apppb.QueuedMessage, agent Agent) error {
	if err := q.put(m); err != nil {
		return err
	}
	q.index.Starting = nil
	q.index.Order = slices.Insert(q.index.Order, 0, m.GetId())
	q.index.Bytes += queuedBytes(m)
	q.index.WaitingForEarlierWork = true
	s.State = apppb.SessionState_SESSION_STATE_IDLE
	a.heldSince(s.GetId(), agent)
	// Once more after a moment, for word the work settled that came
	// between the agent's answer and the wait being noted.
	a.scheduleRetry(s.GetId(), time.Now().Add(a.earlierEvery()))
	if err := q.save(); err != nil {
		return err
	}
	return saveSession(q.tx, s)
}

// heldSince notes that session id's queue is held by agent's earlier
// work, unless already noted, and since when; it is looked at again as
// the agent says, or within earlierPoll.
func (a *App) heldSince(id string, agent Agent) time.Time {
	a.mu.Lock()
	since, ok := a.earlierSince[id]
	if !ok {
		since = time.Now()
		if a.earlierSince == nil {
			a.earlierSince = map[string]time.Time{}
		}
		a.earlierSince[id] = since
	}
	a.mu.Unlock()
	if _, settles := as[Settler](agent); !settles {
		a.scheduleRetry(id, time.Now().Add(a.earlierEvery()))
	}
	return since
}

// earlierEvery and earlierBound are earlierPoll and earlierWait, or what
// tests set instead.
func (a *App) earlierEvery() time.Duration {
	if a.workPoll != 0 {
		return a.workPoll
	}
	return earlierPoll
}

func (a *App) earlierBound() time.Duration {
	if a.workWait != 0 {
		return a.workWait
	}
	return earlierWait
}

func (a *App) forgetEarlier(id string) {
	a.mu.Lock()
	delete(a.earlierSince, id)
	a.mu.Unlock()
}

// resumeEarlier starts s's queue held for earlier work once nothing holds
// it, or fails it, kept and paused, after earlierBound where its agent
// does not say when the work settles. While a turn of s runs, as one its
// process began on its own, it looks again after.
func (a *App) resumeEarlier(tx state.Tx, s *apppb.Session) error {
	id := s.GetId()
	q, err := loadQueue(tx, id)
	if err != nil || !q.index.WaitingForEarlierWork {
		a.forgetEarlier(id)
		return err
	}
	if sessionRunning(s.GetState()) {
		a.scheduleRetry(id, time.Now().Add(a.earlierEvery()))
		return nil
	}
	agent := a.agent(s.GetAgent())
	held, err := a.holdsFor(tx, s, agent)
	if err != nil {
		return err
	}
	if held {
		since := a.heldSince(id, agent)
		if _, settles := as[Settler](agent); settles || time.Since(since) < a.earlierBound() {
			return nil
		}
		// Nothing would end its wait: it is the user's to send again.
		a.forgetEarlier(id)
		q.index.WaitingForEarlierWork, q.index.Paused = false, true
		s.LastTurn = outcome(apppb.TurnStatus_TURN_STATUS_FAILED, ErrEarlierWork.Error())
		s.LastTurn.Code = failureCode(ErrEarlierWork)
		if err := q.save(); err != nil {
			return err
		}
		return saveSession(tx, s)
	}
	a.forgetEarlier(id)
	q.index.WaitingForEarlierWork = false
	if err := q.save(); err != nil {
		return err
	}
	if err := a.advanceQueue(q, s, apppb.StartReason_START_REASON_QUEUE); err != nil {
		return err
	}
	return saveSession(tx, s)
}

// earlierWorkWait says what session id's queue waits on, if it waits for
// earlier work: the provider its process runs with, as last measured.
func earlierWorkWait(tx state.Tx, id string) (*apppb.EarlierWorkWait, error) {
	q, err := loadQueue(tx, id)
	if err != nil || !q.index.GetWaitingForEarlierWork() {
		return nil, err
	}
	wait := &apppb.EarlierWorkWait{}
	b, ok, err := tx.Get(processesName, id)
	if err != nil || !ok {
		return wait, err
	}
	var row apppb.AgentProcess
	if err := proto.Unmarshal(b, &row); err != nil || row.Provider == nil {
		return wait, err
	}
	if row.GetProvider() == "" {
		s, err := loadSession(tx, id)
		if err != nil {
			return nil, err
		}
		wait.StillOn = s.GetAgent()
		return wait, nil
	}
	p, err := loadProvider(tx, row.GetProvider())
	if err == nil {
		wait.StillOn = p.GetName()
	}
	if isNotFound(err) {
		err = nil
	}
	return wait, err
}
