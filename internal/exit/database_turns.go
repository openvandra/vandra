package exit

import (
	"context"
	"encoding/hex"
	"errors"
	"log/slog"
	"time"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
)

// turnRecord deliberately has no fields for messages, tools or error text.
type turnRecord struct {
	started                                      time.Time
	grant, label, caller, agent, provider, model string
	providerKind                                 apppb.ProviderKind
	outcome                                      string
	stop                                         apppb.BridgeStopReason
	kind                                         apppb.BridgeErrorKind
	reason                                       apppb.BridgeErrorReason
	usage                                        *apppb.BridgeUsage
	checkpoint                                   bool
}

func (h Server) record(peer keywire.Peer) *turnRecord {
	r := &turnRecord{started: time.Now(), caller: peer.Key.String(), outcome: "failed"}
	if peer.Guest != nil {
		r.grant = hex.EncodeToString(peer.Guest.Share[:])
	}
	if grants, ok := h.Grants.(interface{ GrantLabel(keywire.Peer) string }); ok {
		r.label = grants.GrantLabel(peer)
	}

	return r
}
func (r *turnRecord) event(ev *apppb.BridgeEvent) {
	if ev.GetNativeNeeded() != nil {
		r.checkpoint = true
	}
	if u := ev.GetUsage(); u != nil {
		r.usage = &apppb.BridgeUsage{Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite, Reasoning: u.Reasoning, ContextWindow: u.ContextWindow}
	}
	if stop := ev.GetStop(); stop != nil {
		r.outcome = "completed"
		r.stop = stop.Reason
	}
	if f := ev.GetError(); f != nil {
		r.outcome = "failed"
		if f.Kind == apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_REFUSED {
			r.outcome = "refused"
		}
		r.kind = f.Kind
		r.reason = f.Reason
	}
}
func (d *Database) finish(r *turnRecord, err error) {
	if r.checkpoint && err == nil {
		return
	}
	if err != nil && r.outcome != "cancelled" {
		r.outcome = "failed"
		r.kind = apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_FAILED
		var rejection *state.Rejection
		if errors.As(err, &rejection) && (rejection.Code == "forbidden" || rejection.Code == "refused") {
			r.outcome = "refused"
			r.kind = apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_REFUSED
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			r.outcome = "cancelled"
		}
	}
	if err := d.insertTurn(r, time.Now(), 200_000); err != nil {
		slog.Error("Exit turn not recorded", "err", err)
	}
}
func (d *Database) insertTurn(r *turnRecord, end time.Time, cap int) error {
	u := r.usage
	var reasoning any
	if u != nil && u.Reasoning != nil {
		reasoning = *u.Reasoning
	}
	tx, err := d.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	_, err = tx.Exec(`INSERT INTO turns(started_ms,ended_ms,duration_ms,grant_id,grant_label,caller,agent,provider,provider_kind,model,outcome,stop_reason,error_kind,error_reason,input,output,cache_read,cache_write,reasoning,context_window) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, r.started.UnixMilli(), end.UnixMilli(), end.Sub(r.started).Milliseconds(), r.grant, r.label, r.caller, bridgeMetadata(r.agent), bridgeMetadata(r.provider), r.providerKind, bridgeMetadata(r.model), r.outcome, r.stop, r.kind, r.reason, u.GetInput(), u.GetOutput(), u.GetCacheRead(), u.GetCacheWrite(), reasoning, u.GetContextWindow())
	if err != nil {
		return err
	}
	_, err = tx.Exec(`DELETE FROM turns WHERE ended_ms < ? OR id IN (SELECT id FROM turns ORDER BY id DESC LIMIT -1 OFFSET ?)`, end.Add(-90*24*time.Hour).UnixMilli(), cap)
	if err != nil {
		return err
	}
	return tx.Commit()
}
func bridgeMetadata(s string) string {
	if len(s) > 512 {
		return s[:512]
	}
	return s
}
