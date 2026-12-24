package agyacp

import "time"

// The wait before a model whose probe failed is probed again: the first,
// doubled after each failure since, up to the last.
const (
	firstProbeWait = time.Minute
	lastProbeWait  = 30 * time.Minute
)

// probeWaits are, by agy version and model, when a model whose probe
// failed may be probed again.
type probeWaits map[probeKey]probeWait

type probeKey struct{ version, model string }

type probeWait struct {
	until time.Time
	wait  time.Duration
}

// waiting says k may not be probed yet at now.
func (w probeWaits) waiting(k probeKey, now time.Time) bool {
	pw, ok := w[k]
	return ok && now.Before(pw.until)
}

// failed records that k's probe failed at now.
func (w probeWaits) failed(k probeKey, now time.Time) {
	wait := firstProbeWait
	if pw, ok := w[k]; ok {
		wait = min(pw.wait*2, lastProbeWait)
	}
	w[k] = probeWait{until: now.Add(wait), wait: wait}
}
