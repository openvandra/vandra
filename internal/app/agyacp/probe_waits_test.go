package agyacp

import (
	"testing"
	"time"
)

// Waits double from a minute and stop at thirty, and are a version's own.
func TestProbeWaitsDoubleUpToHalfAnHour(t *testing.T) {
	w := probeWaits{}
	k := probeKey{"1.0.0", "orchestrator"}
	now := time.Now()
	for range 10 {
		w.failed(k, now)
	}
	if got := w[k].wait; got != lastProbeWait {
		t.Fatalf("wait after ten failures: %v", got)
	}
	if !w.waiting(k, now.Add(lastProbeWait-time.Second)) || w.waiting(k, now.Add(lastProbeWait)) {
		t.Fatal("waited other than the last wait")
	}
	if w.waiting(probeKey{"1.1.0", "orchestrator"}, now) {
		t.Fatal("another agy's model waits")
	}
}
