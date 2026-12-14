package app

import (
	"slices"
	"sync"
	"time"
)

const (
	exitHeartbeat  = 15 * time.Second
	exitProbeLimit = 3 * time.Second
	exitHistory    = 10 * time.Minute
)

type exitSample struct {
	at  time.Time
	rtt time.Duration // zero for an unanswered probe
}

// One window per advertised relay, shared across idle reconnects only
// while the grant, destinations and local dial policy remain identical.
type exitQuality struct {
	mu         sync.Mutex
	samples    map[string][]exitSample
	challenger string
	switched   time.Time
	compared   time.Time
}

func (p *exitPool) qualityFor(fp [32]byte) *exitQuality {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.quality == nil {
		p.quality = make(map[[32]byte]*exitQuality)
	}
	if q := p.quality[fp]; q != nil {
		return q
	}
	if len(p.quality) >= maxExits {
		for old := range p.quality {
			delete(p.quality, old)
			break
		}
	}
	q := &exitQuality{samples: make(map[string][]exitSample)}
	p.quality[fp] = q
	return q
}

func (q *exitQuality) record(via string, now time.Time, rtt time.Duration) {
	q.mu.Lock()
	defer q.mu.Unlock()
	w := q.samples[via]
	if len(w) == 20 {
		w = w[1:]
	}
	q.samples[via] = append(w, exitSample{now, rtt})
}

// Penalize tail latency, jitter above the median and missed heartbeats.
// A timed out request contributes to loss, not an invented RTT.
func (q *exitQuality) score(via string, now time.Time) (time.Duration, bool) {
	var values [20]time.Duration
	rtts := values[:0]
	lost := 0
	for _, s := range q.samples[via] {
		if now.Sub(s.at) > exitHistory {
			continue
		}
		if s.rtt == 0 {
			lost++
		} else {
			rtts = append(rtts, s.rtt)
		}
	}
	n := len(rtts) + lost
	if n < 2 {
		return 0, false
	}
	if len(rtts) == 0 {
		return 2 * exitProbeLimit, true
	}
	slices.Sort(rtts)
	tail := rtts[(len(rtts)*95-1)/100]
	// Keep an isolated stall visible even when it falls above p95.
	jitter := (tail-rtts[(len(rtts)-1)/2])/2 + (rtts[len(rtts)-1]-tail)/4
	return tail + jitter + exitProbeLimit*time.Duration(lost)/time.Duration(n), true
}

func (q *exitQuality) best(relays []string, now time.Time) (string, time.Duration) {
	var best string
	var cost time.Duration
	for _, via := range relays {
		if v, ok := q.score(via, now); ok && v < exitProbeLimit && (best == "" || v < cost) {
			best, cost = via, v
		}
	}
	return best, cost
}

func (q *exitQuality) preferred(relays []string, now time.Time) string {
	q.mu.Lock()
	defer q.mu.Unlock()
	best, _ := q.best(relays, now)
	return best
}

// With less latency than the minimum switching margin, no alternate
// can win. Keep measuring the active link without reserving a guest slot.
func (q *exitQuality) worthComparing(via string, now time.Time) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	cost, ok := q.score(via, now)
	if !ok || cost < 50*time.Millisecond || now.Sub(q.switched) < time.Minute {
		q.challenger = ""
		return false
	}
	// Sample a healthy path's alternatives sparingly. A stalled reply
	// or an outstanding challenge brings the next check forward.
	if cost < 150*time.Millisecond && q.challenger == "" && now.Sub(q.compared) < 2*time.Minute {
		return false
	}
	return true
}

func (q *exitQuality) resetChallenge() {
	q.mu.Lock()
	q.challenger = ""
	q.mu.Unlock()
}

// Require two successive wins by the same healthy challenger. Even after
// that, the pool must still be idle when the new connection is installed.
func (q *exitQuality) better(relays []string, current, candidate string, now time.Time) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	// A failed attempt must not consume the entire idle comparison window.
	q.compared = now
	best, cost := q.best(relays, now)
	old, ok := q.score(current, now)
	if !ok || best != candidate || best == "" || old-cost < max(50*time.Millisecond, old/4) || now.Sub(q.switched) < time.Minute {
		q.challenger = ""
		return false
	}
	won := q.challenger == candidate
	q.challenger = candidate
	return won
}

// A real turn catches stalls that small heartbeats miss. Subtract the
// lender's processing time, never wall-clock timestamps from another Node.
func (l *exitLease) recordTransit(elapsed time.Duration, processingUs int64) time.Duration {
	if processingUs <= 0 || processingUs >= elapsed.Microseconds() {
		return 0
	}
	transit := elapsed - time.Duration(processingUs)*time.Microsecond
	if l.quality != nil && l.via != "" {
		l.quality.record(l.via, time.Now(), min(transit, exitProbeLimit))
	}
	return transit
}
