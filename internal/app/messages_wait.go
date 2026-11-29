package app

// waiter is a tool call waiting for replies to some of its session's asks,
// or for its user to say something.
type waiter struct {
	session string
	// asks are the ids waited for, with the session URI each asked.
	asks map[string]string
	wake chan struct{}
	// heard is set, under App.mu, once its session is told something while
	// it waits: the wait ends for the agent to hear it.
	heard bool
}

// take hands the reply to ask to a waiter of it, if there is one, and says
// whether there was.
func (a *App) take(ask string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for w := range a.waiters {
		if _, ok := w.asks[ask]; ok {
			signal(w.wake)
			return true
		}
	}
	return false
}

// interrupted ends the waits of session, which its user or another
// session said something to, queued until its turn ends.
func (a *App) interrupted(session string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for w := range a.waiters {
		if w.session == session {
			w.heard = true
			signal(w.wake)
		}
	}
}

func (a *App) wasHeard(w *waiter) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return w.heard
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
