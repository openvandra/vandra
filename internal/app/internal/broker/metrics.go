package broker

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

type breaker struct {
	generation uint64
	until      time.Time
	delay      time.Duration
	probe      bool
	failures   [3]time.Time
	slow       [100]bool
	count      int
	late       int
}

func (state *breaker) admit(now time.Time) uint64 {
	if state.probe || now.Before(state.until) {
		return 0
	}
	state.probe = !state.until.IsZero()
	return state.generation + 1
}

func (state *breaker) record(now time.Time, ticket uint64, reason string, slow bool) {
	if ticket != state.generation+1 {
		return
	}
	if reason == "cancelled" || reason == "busy" {
		state.probe = false
		return
	}
	failed := reason != "decided"
	if state.probe && !failed {
		*state = breaker{generation: ticket}
		return
	}
	if failed {
		state.failures = [3]time.Time{state.failures[1], state.failures[2], now}
	}
	index := state.count % len(state.slow)
	if state.slow[index] {
		state.late--
	}
	if slow {
		state.late++
	}
	state.slow[index] = slow
	state.count++
	if state.probe || now.Sub(state.failures[0]) <= 30*time.Second || state.count >= 20 && state.late*20 > min(state.count, len(state.slow)) {
		delay := min(max(time.Minute, 2*state.delay), 15*time.Minute)
		*state = breaker{generation: ticket, until: now.Add(delay), delay: delay}
	}
}

var bounds = []uint64{100, 250, 500, 1000, 2000, 5000, 10000, 25000, 50000, 100000, 150000, 250000, 500000, 1000000, 3000000, 10000000, 30000000, 60000000, 120000000, 300000000, 600000000}

type sample struct {
	at          time.Time
	end, plugin time.Duration
	reason      string
}

type window struct {
	samples [1000]atomic.Pointer[sample]
	next    atomic.Uint64
}

func outcome(err error) string {
	switch {
	case err == nil:
		return "decided"
	case errors.Is(err, context.Canceled), errors.Is(err, ErrRefused):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, ErrOpen):
		return "breaker"
	case errors.Is(err, ErrBusy):
		return "busy"
	case errors.Is(err, ErrInvalid):
		return "invalid"
	default:
		return "crash"
	}
}

func (instance *Instance) finish(invocation Invocation, elapsed time.Duration, deadline time.Time, err error, ticket uint64) {
	now := time.Now()
	reason := outcome(err)
	stored, ok := instance.windows.Load(invocation.Method)
	if !ok {
		stored, _ = instance.windows.LoadOrStore(invocation.Method, new(window))
	}
	history := stored.(*window)
	index := (history.next.Add(1) - 1) % uint64(len(history.samples))
	history.samples[index].Store(&sample{now, now.Sub(invocation.Start), elapsed, reason})
	if ticket == 0 {
		return
	}
	if reason == "decided" && !now.After(deadline) && instance.closedGeneration.Load() == ticket-1 {
		instance.fast.Add(1)
		return
	}
	instance.mu.Lock()
	defer instance.mu.Unlock()
	if ticket != instance.breaker.generation+1 {
		return
	}
	// A late fast-path increment belongs to the previous closed generation.
	if instance.breaker.probe {
		instance.fast.Store(0)
	} else {
		for range min(instance.fast.Swap(0), 100) {
			instance.breaker.record(now, ticket, "decided", false)
		}
	}
	instance.breaker.record(now, ticket, reason, now.After(deadline))
	if !instance.breaker.until.IsZero() || instance.breaker.late > 0 {
		instance.closedGeneration.Store(^uint64(0))
	} else {
		instance.closedGeneration.Store(instance.breaker.generation)
	}
}

func bucket(duration time.Duration) int {
	index, _ := slices.BinarySearch(bounds, uint64((duration+time.Microsecond-1)/time.Microsecond))
	return index
}

func (instance *Instance) Stats(out *apppb.PluginStats) {
	instance.mu.Lock()
	defer instance.mu.Unlock()
	now := time.Now()
	if !instance.breaker.until.IsZero() {
		out.BreakerUntilMs = instance.breaker.until.UnixMilli()
	}
	for method := range budgets {
		stored, ok := instance.windows.Load(method)
		if !ok {
			continue
		}
		history := stored.(*window)
		stats := &apppb.PluginLatency{Method: string(method), UpperUs: slices.Clone(bounds), EndToEnd: make([]uint64, len(bounds)+1), Plugin: make([]uint64, len(bounds)+1), Outcomes: map[string]uint64{}}
		for index := range history.samples {
			item := history.samples[index].Load()
			if item == nil || now.Sub(item.at) > time.Hour {
				continue
			}
			stats.EndToEnd[bucket(item.end)]++
			if item.plugin > 0 {
				stats.Plugin[bucket(item.plugin)]++
			}
			stats.Outcomes[item.reason]++
		}
		out.Latency = append(out.Latency, stats)
	}
}
