package app

import "sync"

// maxAPIBodies bounds the bytes of request bodies the API reads and holds
// at once, all tokens' calls together: the calls under way are bounded
// far above what their bodies at the most would fit in.
const maxAPIBodies = 64 << 20

// bodyBudget counts the bytes of request bodies held.
type bodyBudget struct {
	mu   sync.Mutex
	used int64
}

// take holds n bytes, if they fit.
func (b *bodyBudget) take(n int64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.used+n > maxAPIBodies {
		return false
	}
	b.used += n
	return true
}

// give lets n bytes go.
func (b *bodyBudget) give(n int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.used -= n
}
