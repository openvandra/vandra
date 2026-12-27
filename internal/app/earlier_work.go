package app

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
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
	// session, which the single step loop waits on: the agent answers
	// from what it knows.
	holdsAsk = 500 * time.Millisecond
	// maxHeldAsks bounds the questions one transaction runs again for; past
	// it the agent is taken not to say, and a message about to start
	// starts.
	maxHeldAsks = 3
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

// errAskHeld rolls back a store transaction that needs to know whether
// earlier work holds a session: writes wait on each other, so the agent
// is asked outside, and the transaction run again with its answer.
var errAskHeld = errors.New("app: asking whether earlier work holds a session")

// heldAsk is whether earlier work holds entry, a queued message of a
// session about to start, as its agent answered, or is to be asked.
type heldAsk struct {
	entry int64
	// unasked answers for any entry, that the agent was not asked.
	unasked bool
	h       Holder
	ref     SessionRef
	// asked says held and err are the answer.
	asked bool
	held  bool
	err   error
}

// ask puts k to its agent, within holdsAsk; the caller holds no store
// transaction.
func (k *heldAsk) ask(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), holdsAsk)
	defer cancel()
	k.held, k.err = k.h.Held(ctx, k.ref)
	k.asked = true
	if errors.Is(k.err, ErrEarlierWork) {
		// RPC errors do not carry the bool. Keep the first message queued
		// and let resumeEarlier bound the wait for a definite answer.
		k.held = true
	} else if k.err != nil {
		slog.Warn("asking whether earlier work holds a session", "session", id, "err", k.err)
	}
}

// holdsFor says, from the answer *ask holds for entry, whether earlier
// work holds a turn of s starting now, and with heldErr why its agent
// could not say. Without an answer it notes in *ask what to ask and
// returns errAskHeld, to be returned from the transaction.
func (a *App) holdsFor(tx state.Tx, s *apppb.Session, agent Agent, entry int64, ask **heldAsk) (held bool, heldErr, err error) {
	h, ok := as[Holder](agent)
	if !ok {
		return false, nil, nil
	}
	if k := *ask; k != nil && k.asked && (k.unasked || k.entry == entry) {
		return k.held, k.err, nil
	}
	// As the turn would run: where its agent's own configuration is off,
	// on the provider standing in, chosen with the rest of the
	// transaction, which errAskHeld rolls back.
	provider, refused, err := a.turnProvider(tx, s)
	if err != nil || refused != "" {
		return false, nil, err
	}
	r := ref(s)
	r.Provider = provider
	a.bridgeEffort(s.GetAgent(), &r)
	runAt(agent, &r)
	*ask = &heldAsk{entry: entry, h: h, ref: r}
	return false, nil, errAskHeld
}

// updateAsking is srv.Update, with what fn asks of an agent through a
// heldAsk answered outside the store.
func (a *App) updateAsking(ctx context.Context, id string, fn func(tx state.Tx, ask **heldAsk) error) error {
	var ask *heldAsk
	for asked := 0; ; asked++ {
		err := a.srv.Update(ctx, func(tx state.Tx) error { return fn(tx, &ask) })
		if !errors.Is(err, errAskHeld) {
			return err
		}
		if asked == maxHeldAsks {
			ask = &heldAsk{unasked: true, asked: true, err: errTooManyAsks}
			continue
		}
		ask.ask(id)
	}
}

var errTooManyAsks = errors.New("app: asked too often whether earlier work holds a session")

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
	delete(a.earlierUnanswered, id)
	a.mu.Unlock()
}

// unansweredSince notes that session id's agent did not say whether
// earlier work holds its queue, and returns since when it has not.
func (a *App) unansweredSince(id string) time.Time {
	a.mu.Lock()
	defer a.mu.Unlock()
	since, ok := a.earlierUnanswered[id]
	if !ok {
		since = time.Now()
		if a.earlierUnanswered == nil {
			a.earlierUnanswered = map[string]time.Time{}
		}
		a.earlierUnanswered[id] = since
	}
	return since
}

func (a *App) answered(id string) {
	a.mu.Lock()
	delete(a.earlierUnanswered, id)
	a.mu.Unlock()
}

// failEarlier ends the wait of s's queue q, which nothing would end: its
// message stays queued, the queue paused and the session's last turn
// failed, for the user to send it again.
func (a *App) failEarlier(tx state.Tx, q *sessionQueue, s *apppb.Session) error {
	a.forgetEarlier(s.GetId())
	q.index.WaitingForEarlierWork, q.index.Paused = false, true
	s.LastTurn = outcome(apppb.TurnStatus_TURN_STATUS_FAILED, ErrEarlierWork.Error())
	s.LastTurn.Code = failureCode(ErrEarlierWork)
	if err := q.save(); err != nil {
		return err
	}
	return saveSession(tx, s)
}

// resumeEarlier starts s's queue held for earlier work once nothing holds
// it, or fails it, kept and paused, after earlierBound where its agent
// does not say when the work settles, or does not say whether it holds.
// While a turn of s runs, as one its process began on its own, or while
// its agent cannot say, it looks again after earlierEvery.
func (a *App) resumeEarlier(tx state.Tx, s *apppb.Session, ask **heldAsk) error {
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
	var entry int64
	if len(q.index.GetOrder()) > 0 {
		entry = q.index.GetOrder()[0]
	}
	held, heldErr, err := a.holdsFor(tx, s, agent, entry, ask)
	if err != nil {
		return err
	}
	if heldErr != nil {
		// Its agent may be starting again, as when it said settled for
		// all: the queue keeps waiting, to be asked again, within a bound
		// from when it stopped answering.
		a.heldSince(id, agent)
		if time.Since(a.unansweredSince(id)) < a.earlierBound() {
			a.scheduleRetry(id, time.Now().Add(a.earlierEvery()))
			return nil
		}
		return a.failEarlier(tx, q, s)
	}
	a.answered(id)
	if held {
		since := a.heldSince(id, agent)
		if _, settles := as[Settler](agent); settles || time.Since(since) < a.earlierBound() {
			return nil
		}
		return a.failEarlier(tx, q, s)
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
