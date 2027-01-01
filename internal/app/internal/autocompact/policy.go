// Package autocompact implements the shipped automatic compaction policy.
package autocompact

const (
	ID      = "auto-compact"
	Default = 300_000
)

// OnTurnEnd consumes a fresh main-context measurement. One crossing buys
// one attempt, even if it fails or the summary is still too large.
func (p *Policy) OnTurnEnd(tokens, threshold int64, blocked, compacted bool) (attempt, stillBlocked bool) {
	if compacted || tokens <= 0 {
		return false, blocked
	}
	if threshold == 0 {
		return false, false
	}
	if tokens < threshold {
		return false, false
	}
	return !blocked, blocked
}
