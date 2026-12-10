package app

import "sync"

// shareFollowers remembers which shares read which session's transcript,
// so that a change to the transcript wakes the shares' own logs, which
// the state server knows only by their share names. A share stays until
// the set is full; waking a log nobody follows costs nothing.
type shareFollowers struct {
	mu   sync.Mutex
	logs map[string]map[string]struct{} // session -> share log names
	n    int
}

func (f *shareFollowers) add(session, log string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.logs == nil {
		f.logs = map[string]map[string]struct{}{}
	}
	m := f.logs[session]
	if _, ok := m[log]; ok {
		return
	}
	if f.n >= maxShares {
		f.logs, f.n = map[string]map[string]struct{}{}, 0
		m = nil
	}
	if m == nil {
		m = map[string]struct{}{}
		f.logs[session] = m
	}
	m[log] = struct{}{}
	f.n++
}

func (f *shareFollowers) of(session string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.logs[session]))
	for log := range f.logs[session] {
		out = append(out, log)
	}
	return out
}

// transcriptChanged wakes the readers of session's transcript: members,
// the guests of every share that reads it, and the follows waiting on it.
func (a *App) transcriptChanged(session string) {
	a.srv.LogChanged(transcript(session))
	a.followWaits.changed(session)
	for _, log := range a.followers.of(session) {
		a.srv.LogChanged(log)
	}
}

// liveChanged wakes the readers of session's live log: members, Nodes,
// the guests of every share that follows it, and the follows waiting on
// it.
func (a *App) liveChanged(session string) {
	a.srv.LogChanged(liveLog(session))
	a.followWaits.changed(session)
	for _, log := range a.liveFollowers.of(session) {
		a.srv.LogChanged(log)
	}
}
