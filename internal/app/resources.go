package app

import (
	"context"
	"log/slog"
	"runtime"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

const resourcesName = "resources"

func (a *App) startResources(ctx context.Context) {
	var history []*apppb.MemorySample
	var swap swapWindow
	var published *apppb.MachineResources
	sample := func() {
		r := &apppb.MachineResources{Cores: uint32(runtime.NumCPU()), SampledMs: time.Now().UnixMilli()}
		readHost(r)
		swap.record(r)
		if free, err := diskFree(a.DataDir); err == nil {
			r.DiskFreeBytes = &free
		}
		history = recordMemory(history, r)
		r.History = history
		if !resourceUpdateDue(published, r) {
			return
		}
		if err := a.publishResources(ctx, r); err != nil {
			if ctx.Err() == nil {
				slog.Warn("machine resources not shown", "error", err)
			}
			return
		}
		published = r
	}
	// Check pressure before recovering turns left in the queue at shutdown.
	sample()
	a.turns.Go(func() {
		t := time.NewTicker(processesEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				sample()
			}
		}
	})
}

// Keep sampling between minute summaries. Publish pressure transitions
// immediately so neither admission nor recovery waits for the next minute.
func resourceUpdateDue(last, next *apppb.MachineResources) bool {
	const minute = int64(time.Minute / time.Millisecond)
	return last == nil || last.SampledMs/minute != next.SampledMs/minute ||
		(last.RapidSwapGrowthBytes != nil) != (next.RapidSwapGrowthBytes != nil) ||
		criticalMemory(last) != criticalMemory(next) || memoryBelow(last, .15) != memoryBelow(next, .15)
}

func recordMemory(history []*apppb.MemorySample, r *apppb.MachineResources) []*apppb.MemorySample {
	minute := time.UnixMilli(r.SampledMs).Truncate(time.Minute).UnixMilli()
	if n := len(history); n > 0 && history[n-1].MinuteMs > minute {
		history = nil
	}
	for len(history) > 0 && minute-history[0].MinuteMs >= time.Hour.Milliseconds() {
		history = history[1:]
	}
	available := r.AvailableBytes
	if r.CgroupAvailableBytes != nil && (available == nil || *r.CgroupAvailableBytes < *available) {
		available = r.CgroupAvailableBytes
	}
	if available == nil {
		return history
	}
	if n := len(history); n > 0 && history[n-1].MinuteMs == minute {
		last := history[n-1]
		last.AvailableBytes = min(last.AvailableBytes, *available)
		return history
	}
	return append(history, &apppb.MemorySample{MinuteMs: minute, AvailableBytes: *available})
}
