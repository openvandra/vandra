package app

// waiter is a tool call waiting for replies to some of its session's asks,
// or for its user to say something. It follows the event log; the App
// keeps it only so that a reply goes to it rather than to its session,
// and so that two sessions do not wait on each other.
type waiter struct {
	session string
	// asks are the ids waited for, with the session URI each asked.
	asks map[string]string
}

// take says whether a waiter waits for the reply to ask, which it then
// takes, rather than its session hearing it as a message.
func (a *App) take(ask string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for w := range a.waiters {
		if _, ok := w.asks[ask]; ok {
			return true
		}
	}
	return false
}

// startWait registers w unless it would close a cycle: a session it waits
// on waiting on it in turn.
func (a *App) startWait(w *waiter) bool {
	me := a.sessionURI(w.session)
	a.mu.Lock()
	defer a.mu.Unlock()
	for other := range a.waiters {
		for _, to := range other.asks {
			if to != me {
				continue
			}
			for _, mine := range w.asks {
				if mine == a.sessionURI(other.session) {
					return false
				}
			}
		}
	}
	a.waiters[w] = struct{}{}
	return true
}

func (a *App) endWait(w *waiter) {
	a.mu.Lock()
	delete(a.waiters, w)
	a.mu.Unlock()
}

func signal(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}
