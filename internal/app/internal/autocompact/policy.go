// Package autocompact implements the shipped automatic compaction policy.
package autocompact

const (
	ID      = "auto-compact"
	Default = 300_000
)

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
