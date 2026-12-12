package app

import (
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/apppb"
)

func TestResourceMemoryHistory(t *testing.T) {
	var history []*apppb.MemorySample
	record := func(at time.Duration, bytes uint64) {
		history = recordMemory(history, &apppb.MachineResources{SampledMs: at.Milliseconds(), AvailableBytes: &bytes})
	}
	for i := range 90 {
		record(time.Duration(i)*time.Minute, 100)
	}
	record(89*time.Minute+15*time.Second, 0)
	record(89*time.Minute+30*time.Second, 80)
	if len(history) != 60 || history[0].MinuteMs != (30*time.Minute).Milliseconds() || history[59].AvailableBytes != 0 {
		t.Fatal(history)
	}
	record(time.Minute, 5)
	if len(history) != 1 || history[0].AvailableBytes != 5 {
		t.Fatal(history)
	}
}

func TestRapidSwapGrowth(t *testing.T) {
	var w swapWindow
	sample := func(second int64, used, want uint64) {
		t.Helper()
		total := uint64(1000)
		r := &apppb.MachineResources{SampledMs: second * 1000, SwapUsedBytes: &used, TotalBytes: &total}
		w.record(r)
		if r.GetRapidSwapGrowthBytes() != want || want == 0 && criticalMemory(r) {
			t.Fatalf("at %d seconds, got %v, want growth %d", second, r, want)
		}
	}
	sample(0, 600, 0)
	sample(10, 300, 0)
	sample(20, 349, 0)
	sample(30, 350, 50)
	sample(40, 360, 60)
	sample(50, 360, 60)
	sample(60, 360, 60)
	sample(70, 360, 60)
	sample(80, 360, 0)
	sample(150, 500, 0)
	sample(140, 600, 0)
	w.record(&apppb.MachineResources{SampledMs: 150000})
	sample(160, 900, 0)
}
