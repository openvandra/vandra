package app

import (
	"context"
	"log/slog"
	"runtime"
	"time"

	"github.com/Bowl42/vandra/internal/apppb"
)

const resourcesName = "resources"

func (a *App) startResources(ctx context.Context) {
	var history []*apppb.MemorySample
	var swap swapWindow
	sample := func() {
		r := &apppb.MachineResources{Cores: uint32(runtime.NumCPU()), SampledMs: time.Now().UnixMilli()}
		readHost(r)
		swap.record(r)
		if free, err := diskFree(a.DataDir); err == nil {
			r.DiskFreeBytes = &free
		}
		history = recordMemory(history, r)
		r.History = history
		if err := a.publishResources(ctx, r); err != nil && ctx.Err() == nil {
			slog.Warn("machine resources not shown", "error", err)
		}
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
