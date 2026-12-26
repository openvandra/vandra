package app

import (
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

type swapWindow struct {
	readings []swapReading
}

type swapReading struct {
	at   int64
	used uint64
}

// The host's available percentage can stay high while it pages out
// memory. Count growth from a recent low, not old pages still in swap.
func (w *swapWindow) record(r *apppb.MachineResources) {
	if r.SwapUsedBytes == nil || r.GetTotalBytes() == 0 {
		w.readings = nil
		return
	}
	now, used := r.SampledMs, r.GetSwapUsedBytes()
	if n := len(w.readings); n > 0 && now <= w.readings[n-1].at {
		w.readings = nil
	}
	low := used
	for _, reading := range w.readings {
		if now-reading.at <= time.Minute.Milliseconds() {
			low = min(low, reading.used)
		}
	}
	if growth := used - low; float64(growth) >= .05*float64(r.GetTotalBytes()) {
		r.RapidSwapGrowthBytes = &growth
	}
	if len(w.readings) == int(time.Minute/processesEvery) {
		w.readings = w.readings[1:]
	}
	w.readings = append(w.readings, swapReading{now, used})
}
