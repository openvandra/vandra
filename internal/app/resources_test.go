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
