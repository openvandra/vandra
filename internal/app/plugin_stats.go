package app

import (
	"slices"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/broker"
	"github.com/openvandra/vandra/internal/apppb"
)

// statsWindow bounds the recent calls whose decision times stats keep.
const statsWindow = 256

// pluginStats are how one instance has run on this Node since it started.
type pluginStats struct {
	broker                               broker.Instance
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

// reset forgets the last error, as a restart does.
func (s *pluginStats) reset() {
	s.broker.Reset()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastError, s.lastErrorAt = "", time.Time{}
}

func (s *pluginStats) proto(id string) *apppb.PluginStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := &apppb.PluginStats{Instance: id, Calls: s.calls, Failures: s.failures, Timeouts: s.timeouts, Fallbacks: s.fallbacks, LastError: s.lastError}
	s.broker.Stats(out)
	if !s.lastErrorAt.IsZero() {
		out.LastErrorMs = s.lastErrorAt.UnixMilli()
	}
	n := min(s.n, statsWindow)
	if n == 0 {
		return out
	}
	sorted := slices.Clone(s.recent[:n])
	slices.Sort(sorted)
	out.P50Us = uint64(sorted[n/2].Microseconds())
	out.P99Us = uint64(sorted[(n*99)/100].Microseconds())
	return out
}
