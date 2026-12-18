package app

import "log/slog"

// Settler is an agent that refuses a turn with ErrEarlierWork while a
// process an earlier Node left carries work, and says when that may have
// changed. A turn it refuses waits for that, however long the work takes;
// one of an agent that is not a Settler fails, as nothing would end its
// wait.
type Settler interface {
	// Settles has the agent call settled with a session's id once the
	// process an earlier Node left it ends or is known done with its work,
	// and with "" where it cannot say which, as when it starts again;
	// settled does not block.
	Settles(settled func(id string))
}

// earlierSettled wakes the turn of session id waiting for earlier work, or with
// id "", every such turn: each tries again, and waits again if the work
// goes on.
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

// earlierWake registers what wakes t, session id's turn, while it waits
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
		t.earlierWaiting = false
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

// awaitEarlierWork has t, refused for earlier work, wait until its agent
// says the work may have ended, or until the session's process is asked
// to stop: then t stops it, ending the work, and tries again at once.
// Only t's cancellation ends the wait otherwise; a wait has no bound, as
// the work it waits on has none, and every event that ends it is told.
func (a *App) awaitEarlierWork(id string, t *turn, wake <-chan struct{}) error {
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
	}
	if ask, ok := a.takeStop(id); ok {
		a.stopEarlier(t, ask)
	}
	return nil
}

// stopEarlier does a stop asked of session id's process while t waits on
// it: no call of t's runs on the agent, so its process may be stopped
// without ending t, which then runs with the session's settings. A start
// asked meanwhile is the turn's own to make.
func (a *App) stopEarlier(t *turn, ask stopAsk) {
	id := t.ref.ID
	defer func() {
		a.mu.Lock()
		delete(a.stopping, id)
		a.mu.Unlock()
		a.pokeProcesses()
	}()
	st, ok := as[Stopping](t.agent)
	if ask.start || !ok {
		return
	}
	if err := st.StopSession(t.ctx, t.ref); err != nil && t.ctx.Err() == nil {
		slog.Warn("stopping earlier work", "session", id, "error", err)
	}
}
