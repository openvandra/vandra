package app

import "sync"

// eventWakes wake what in this process waits for an event of a session:
// emit closes the session's channel as it appends one. A waiter takes the
// channel before it reads the state it waits on, so an event committed
// after that read wakes it; it reads again in a transaction of its own,
// which runs after the one that emitted, so it sees what that committed.
// A wake for a transaction that is then undone is only a needless read.
type eventWakes struct {
	mu sync.Mutex
	// by holds a channel only for sessions someone waits on: one at most
	// for each.
	by map[string]chan struct{}
}

var eventWaits = eventWakes{by: map[string]chan struct{}{}}

// watch is closed at the next event of session.
func (w *eventWakes) watch(session string) <-chan struct{} {
	w.mu.Lock()
	defer w.mu.Unlock()
	ch := w.by[session]
	if ch == nil {
		ch = make(chan struct{})
		w.by[session] = ch
	}
	return ch
}

func (w *eventWakes) tell(session string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if ch := w.by[session]; ch != nil {
		close(ch)
		delete(w.by, session)
	}
}
