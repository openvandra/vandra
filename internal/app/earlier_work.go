package app

import (
	"errors"
	"log/slog"
	"time"
)

// Settler is an agent that refuses a turn with ErrEarlierWork while a
// process an earlier Node left carries work, and says when that may have
// changed. A turn it refuses waits for that, however long the work takes;
// one of an agent that is not a Settler, or no longer is, tries again
// every workPoll and fails after workWait, as nothing else would end its
// wait.
type Settler interface {
	// Settles has the agent call settled with a session's id once the
	// process an earlier Node left it ends or is known done with its work,
	// and with "" where it cannot say which, as when it starts again;
	// settled does not block.
	Settles(settled func(id string))
}

// Bounds for a turn refused for earlier work by an agent that does not
// say when it settles.
const (
	earlierWait = 2 * time.Minute
	earlierPoll = time.Second
)

// earlierSettled wakes the turn of session id waiting for earlier work, or
// with id "", every such turn: each tries again, and waits again if the
// work goes on.
func (a *App) earlierSettled(id string) {
	a.mu.Lock()
	for s, wake := range a.earlierWaits {
		if id == "" || s == id {
			select {
			case wake <- struct{}{}:
			default:
			}
		}
	}
	a.mu.Unlock()
	a.pokeProcesses()
}

// earlierWake registers what wakes t, session id's turn, while it may wait
// for earlier work; done forgets it.
func (a *App) earlierWake(id string, t *turn) (wake chan struct{}, done func()) {
	wake = make(chan struct{}, 1)
	a.mu.Lock()
	if a.earlierWaits == nil {
		a.earlierWaits = map[string]chan struct{}{}
	}
	a.earlierWaits[id] = wake
	a.mu.Unlock()
	return wake, func() {
		a.mu.Lock()
		if a.earlierWaits[id] == wake {
			delete(a.earlierWaits, id)
		}
		t.earlierWaiting, t.earlierHeld = false, false
		a.mu.Unlock()
	}
}

// waitingEarlier says whether session id's turn waits for earlier work.
func (a *App) waitingEarlier(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	t := a.active[id]
	return t != nil && t.earlierWaiting
}

// heldByEarlier says whether session id's turn is held by earlier work,
// waiting or trying again, its prompt not yet given: stopping the
// session's process then ends that work, not the turn.
func (a *App) heldByEarlier(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	t := a.active[id]
	return t != nil && t.earlierHeld && !t.submitted.Load()
}

// awaitEarlierWork has t, refused for earlier work since since, wait
// until it may go on: as its agent says the work may have ended, or the
// session's process is asked to stop, which t then does, ending the work.
// A process that began a turn of its own is followed by t meanwhile, as
// no other turn of the session runs to follow it, and its work cannot
// settle unfollowed. With an agent that says when work settles the wait
// has no bound, as the work has none; with one that does not, it ends
// with ErrEarlierWork after earlierWait.
func (a *App) awaitEarlierWork(id string, t *turn, out *output, wake <-chan struct{}, since time.Time) error {
	if followed, err := a.followEarlier(t, out); followed || err != nil {
		return err
	}
	var poll <-chan time.Time
	if _, settles := as[Settler](t.agent); !settles {
		wait, every := a.workWait, a.workPoll
		if wait == 0 {
			wait, every = earlierWait, earlierPoll
		}
		left := time.Until(since.Add(wait))
		if left <= 0 {
			return ErrEarlierWork
		}
		timer := time.NewTimer(min(every, left))
		defer timer.Stop()
		poll = timer.C
	}
	a.mu.Lock()
	t.earlierWaiting = true
	a.mu.Unlock()
	a.pokeProcesses()
	defer func() {
		a.mu.Lock()
		t.earlierWaiting = false
		a.mu.Unlock()
		a.pokeProcesses()
	}()
	select {
	case <-t.ctx.Done():
		return t.ctx.Err()
	case <-wake:
	case <-poll:
	}
	if ask, ok := a.takeStop(id); ok {
		a.stopEarlier(t, ask)
	}
	return nil
}

// followEarlier follows the turn t's session process began on its own, if
// it did, and says whether it did.
func (a *App) followEarlier(t *turn, out *output) (bool, error) {
	w, ok := as[Waker](t.agent)
	if !ok || !w.Awake(t.ref) {
		return false, nil
	}
	err := w.FollowWoken(t.ctx, t.ref, out)
	if t.ctx.Err() != nil {
		return true, t.ctx.Err()
	}
	if err != nil && !errors.Is(err, ErrNoTurn) {
		slog.Warn("following earlier work", "session", t.ref.ID, "error", err)
	}
	return true, nil
}

// stopEarlier does a stop asked of session id's process while t waits on
// it: no call of t's runs on the agent, so its process may be stopped
// without ending t, which then runs with the session's settings. A start
// asked meanwhile is the turn's own to make, and a stop only of an idle
// process is refused, as doStop would.
func (a *App) stopEarlier(t *turn, ask stopAsk) {
	id := t.ref.ID
	defer func() {
		a.mu.Lock()
		delete(a.stopping, id)
		a.mu.Unlock()
		a.pokeProcesses()
	}()
	st, ok := as[Stopping](t.agent)
	if ask.start || ask.idleOnly || !ok {
		return
	}
	if err := st.StopSession(t.ctx, t.ref); err != nil && t.ctx.Err() == nil {
		slog.Warn("stopping earlier work", "session", id, "error", err)
	}
}
