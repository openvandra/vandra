package app

import (
	"context"
	"log/slog"
	"runtime"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const resourcesName = "resources"

func (a *App) resourcesLoop(ctx context.Context) {
	t := time.NewTicker(processesEvery)
	defer t.Stop()
	var history []*apppb.MemorySample
	for {
		r := &apppb.MachineResources{Cores: uint32(runtime.NumCPU()), SampledMs: time.Now().UnixMilli()}
		readHost(r)
		if free, err := diskFree(a.DataDir); err == nil {
			r.DiskFreeBytes = &free
		}
		history = recordMemory(history, r)
		r.History = history
		b, err := proto.Marshal(r)
		if err == nil {
			err = a.srv.Update(ctx, func(tx state.Tx) error {
				return tx.Put(resourcesName, "machine", b)
			})
		}
		if err != nil && ctx.Err() == nil {
			slog.Warn("machine resources not shown", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func recordMemory(history []*apppb.MemorySample, r *apppb.MachineResources) []*apppb.MemorySample {
	minute := time.UnixMilli(r.SampledMs).Truncate(time.Minute).UnixMilli()
	if n := len(history); n > 0 && history[n-1].MinuteMs > minute {
		history = nil
	}
	for len(history) > 0 && minute-history[0].MinuteMs >= time.Hour.Milliseconds() {
		history = history[1:]
	}
	if r.AvailableBytes == nil {
		return history
	}
	if n := len(history); n > 0 && history[n-1].MinuteMs == minute {
		last := history[n-1]
		last.AvailableBytes = min(last.AvailableBytes, *r.AvailableBytes)
		return history
	}
	return append(history, &apppb.MemorySample{MinuteMs: minute, AvailableBytes: *r.AvailableBytes})
}
