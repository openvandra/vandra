package bridgeconv

import (
	"slices"
	"time"
)

const exitIdle = 15 * time.Minute

func (h *held[R]) stopIdle() {
	if h.idle != nil {
		h.idle.Stop()
		h.idle = nil
	}
}

// Both a finished answer and a tool call waiting on the borrower are idle.
// The pool lock orders a delayed timer against the next claim and release.
func (t *Runs[R]) startIdle(h *held[R]) {
	if !t.Exit {
		return
	}
	used := h.used
	h.idle = time.AfterFunc(exitIdle, func() {
		t.mu.Lock()
		if h.busy || h.used != used || !slices.Contains(t.runs, h) {
			t.mu.Unlock()
			return
		}
		t.ended(h, "expired")
		t.remove(h)
		t.mu.Unlock()
		t.end([]*held[R]{h}, true)
	})
}
