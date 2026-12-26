package exit

import (
	"context"
	"encoding/hex"
	"errors"
	"log/slog"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

const modelRejected = apppb.BridgeErrorReason_BRIDGE_ERROR_REASON_MODEL_NOT_OFFERED

type turnRecord struct {
	grant, outcome string
	reason         apppb.BridgeErrorReason
	usage          *apppb.BridgeUsage
	checkpoint     bool
}

func (h Server) record(peer keywire.Peer) *turnRecord {
	r := &turnRecord{outcome: "failed"}
	if peer.Guest != nil {
		r.grant = hex.EncodeToString(peer.Guest.Share[:])
	}
	return r
}
func (r *turnRecord) event(ev *apppb.BridgeEvent) {
	if ev.GetNativeNeeded() != nil {
		r.checkpoint = true
	}
	if u := ev.GetUsage(); u != nil {
		r.usage = &apppb.BridgeUsage{Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite, Reasoning: u.Reasoning, ContextWindow: u.ContextWindow, CacheWrite_5M: u.CacheWrite_5M, CacheWrite_1H: u.CacheWrite_1H}
	}
	if stop := ev.GetStop(); stop != nil {
		r.outcome = "completed"
	}
	if f := ev.GetError(); f != nil {
		r.outcome = "failed"
		if f.Kind == apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_REFUSED {
			r.outcome = "refused"
		}
		r.reason = f.Reason
	}
}
func (d *Database) finish(r *turnRecord, err error) {
	if r.checkpoint && err == nil {
		return
	}
	if err != nil && r.outcome != "cancelled" {
		r.outcome = "failed"
		var rejection *state.Rejection
		if errors.As(err, &rejection) && (rejection.Code == "forbidden" || rejection.Code == "refused") {
			r.outcome = "refused"
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			r.outcome = "cancelled"
		}
	}
	if err := d.insertTurn(r, time.Now()); err != nil {
		slog.Error("Exit usage not recorded")
	}
}

func (d *Database) insertTurn(r *turnRecord, end time.Time) error {
	hour := end.Unix() / 3600
	u := r.usage
	tx, err := d.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	_, err = tx.Exec(`INSERT INTO hourly VALUES(?,?,1,?,?,?,?,?,?,?,?,?,?)
 ON CONFLICT(grant_id,utc_hour) DO UPDATE SET requests=requests+1,
 input=input+excluded.input,output=output+excluded.output,
 cache_read=cache_read+excluded.cache_read,cache_write=cache_write+excluded.cache_write,
 reasoning=reasoning+excluded.reasoning,completed=completed+excluded.completed,
 refused=refused+excluded.refused,cancelled=cancelled+excluded.cancelled,
 failed=failed+excluded.failed,model_rejected=model_rejected+excluded.model_rejected`,
		r.grant, hour, u.GetInput(), u.GetOutput(), u.GetCacheRead(), u.GetCacheWrite(), u.GetReasoning(),
		r.outcome == "completed", r.outcome == "refused", r.outcome == "cancelled", r.outcome == "failed", r.reason == modelRejected)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(pruneHours, hour); err != nil {
		return err
	}
	return tx.Commit()
}
