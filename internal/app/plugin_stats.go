package app

import (
	"sync"
	"time"
)

// statsWindow bounds the recent calls whose decision times stats keep.
const statsWindow = 256

// pluginStats are how one instance has run on this Node since it started.
type pluginStats struct {
	mu                                   sync.Mutex
	calls, failures, timeouts, fallbacks uint64
	recent                               [statsWindow]time.Duration
	n                                    int
	lastError                            string
	lastErrorAt                          time.Time
}

// statsBook holds the stats of each instance that ran here; one per
// instance id of the control document, which bounds it.
type statsBook struct {
	mu sync.Mutex
	of map[string]*pluginStats
}

func (b *statsBook) get(id string) *pluginStats {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.of == nil {
		b.of = map[string]*pluginStats{}
	}
	s := b.of[id]
	if s == nil {
		s = &pluginStats{}
		b.of[id] = s
	}
	return s
}

// call records one call that took took; why, if not "", is why it was
// answered with the kernel's default instead.
func (s *pluginStats) call(took time.Duration, why string, failed, timedOut bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	s.recent[s.n%statsWindow] = took
	s.n++
	if failed {
		s.failures++
	}
	if timedOut {
		s.timeouts++
	}
	if why != "" {
		s.fallbacks++
		s.lastError, s.lastErrorAt = why, time.Now()
	}
}
