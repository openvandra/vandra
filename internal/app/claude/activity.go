package claude

import (
	"encoding/json"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

// retryID and compactingID are the live items of Claude Code retrying a
// request and compacting the conversation, each replaced as it changes.
const (
	retryID      = "retry"
	compactingID = "compacting"
)

// retry shows Claude Code retrying a request that failed, until the next
// one goes through.
func (t *turn) retry(f frame) error {
	var why string
	_ = json.Unmarshal(f.RetryError, &why)
	r := &apppb.AgentRetry{Attempt: f.Attempt, Max: f.MaxRetries, DelayMs: f.RetryDelayMs, Error: truncate(why, maxTitle)}
	if f.ErrorStatus != nil {
		r.Status = *f.ErrorStatus
	}
	t.retrying = true
	return t.out.Live(app.Live{Item: &apppb.Item{Id: retryID, Kind: &apppb.Item_Retry{Retry: r}}})
}

// status shows a compaction while Claude Code says it compacts; the
// transcript then holds it.
func (t *turn) status(f frame) error {
	now := f.Status != nil && *f.Status == "compacting"
	if now == t.compacting {
		return nil
	}
	t.compacting = now
	if !now {
		return t.out.Live(app.Live{Replaces: compactingID})
	}
	return t.out.Live(app.Live{Item: &apppb.Item{Id: compactingID, Kind: &apppb.Item_Compaction{Compaction: &apppb.Compaction{}}}})
}
