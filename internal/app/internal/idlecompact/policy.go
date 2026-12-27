// Package idlecompact implements the shipped idle compaction policy.
package idlecompact

const (
	ID      = "idle-compact"
	Default = 300_000
)

func Threshold(tokens int32, window int64) int64 {
	if window > 0 {
		return min(int64(tokens), window*7/10)
	}
	return int64(tokens)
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
