package app

import "sync"

// workGroup is what Run waits for as it ends. Its own loops, and work
// begun by what it waits for already, may use Go; a request, which can
// come as Run ends, uses begin.
type workGroup struct {
	sync.WaitGroup
	mu     sync.Mutex
	closed bool
}

// begin runs f unless the group is closed, and says whether it does.
func (g *workGroup) begin(f func()) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return false
	}
	g.Go(f)
	return true
}

// closeAndWait lets no request begin more, and waits for what runs.
func (g *workGroup) closeAndWait() {
	g.mu.Lock()
	g.closed = true
	g.mu.Unlock()
	g.Wait()
}
