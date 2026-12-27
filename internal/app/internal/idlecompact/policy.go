// Package idlecompact implements the shipped idle compaction policy.
package idlecompact

const (
	ID      = "idle-compact"
	Default = 300_000

	// Claude Code 2.1.318, at 100% only. Synthetic tool loops first
	// compacted near 67k, 95k, 167k and 967k for 100k, 128k, 200k
	// and 1M windows. Other percentages do not scale this reserve.
	claudeReserve = 33_000
	minGap        = 10_000
)

func Threshold(tokens int32, window int64) int64 {
	if window > 0 {
		// Leave room for a native fallback even at 100k and 128k.
		// On smaller models prioritize the capacity over the gap.
		room := max(window/2, window-claudeReserve-minGap)
		return min(int64(tokens), window*7/10, room)
	}
	return int64(tokens)
}

// ClaudeWindow converts the Node's effective idle threshold into the
// 100% CLI window. The CLI has a 100k minimum and caps it at model capacity.
func ClaudeWindow(threshold int64) int64 {
	gap := min(20_000, max(minGap, threshold/10))
	return max(100_000, threshold+gap+claudeReserve)
}

// Decide consumes a fresh main-context measurement. One crossing buys
// one attempt, even if it fails or the summary is still too large.
func Decide(tokens, threshold int64, blocked bool) (attempt, stillBlocked bool) {
	if threshold == 0 {
		return false, false
	}
	if tokens <= 0 {
		return false, blocked
	}
	if tokens < threshold {
		return false, false
	}
	return !blocked, blocked
}
