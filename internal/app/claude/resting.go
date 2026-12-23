package claude

import (
	"context"
	"sync"
)

// StopResting ends every Claude Code between turns, as Close does, letting
// each finish writing, but leaves the agent running: a session's next turn
// starts its Claude Code anew, once the one ending has.
func (a *Agent) StopResting(context.Context) error {
	a.mu.Lock()
	ending := map[string]*session{}
	for id, cur := range a.procs {
		if !cur.busy && cur.ending == nil && cur.proc != nil && cur.proc.isResting() {
			cur.busy, cur.ending = true, make(chan struct{})
			ending[id] = cur
		}
	}
	a.mu.Unlock()
	var wg sync.WaitGroup
	for id, cur := range ending {
		wg.Go(func() { _ = a.finish(id, cur) })
	}
	wg.Wait()
	return nil
}
