//go:build codexreal

package codex

import (
	"context"
	"net/http"
	"testing"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestRealRateLimitHeadersReachOutput(t *testing.T) {
	a := realAgentWithModel(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("x-codex-primary-used-percent", "40")
		w.Header().Set("x-codex-primary-window-minutes", "300")
		w.Header().Set("x-codex-primary-reset-at", "1800000000")
		w.Header().Set("x-codex-secondary-used-percent", "93")
		w.Header().Set("x-codex-secondary-window-minutes", "10080")
		w.Header().Set("x-codex-secondary-reset-at", "1900000000")
		fakeModel(w, r)
	})
	rec := &recorder{answer: optionAllow}
	if err := a.Turn(realCtx(t), realSession(t), app.Prompt{Text: "make a file"}, rec); err != nil {
		t.Fatal(err)
	}
	var primary, secondary bool
	for _, batch := range rec.limits {
		for _, w := range batch {
			primary = primary || w.GetKind() == apppb.LimitKind_LIMIT_KIND_FIVE_HOUR && w.GetUsedFraction() == .4 && w.GetResetsAtMs() == 1800000000000
			secondary = secondary || w.GetKind() == apppb.LimitKind_LIMIT_KIND_WEEK && w.GetUsedFraction() == .93 && w.GetStatus() == apppb.LimitStatus_LIMIT_STATUS_WARNING && w.GetResetsAtMs() == 1900000000000
		}
	}
	if !primary || !secondary {
		t.Fatalf("model headers did not reach Output: %v", rec.limits)
	}
}

func TestRealEngineRateLimitHeadersReachCaller(t *testing.T) {
	model := &engineModel{}
	a := realAgentWithModel(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("x-codex-primary-used-percent", "40")
		w.Header().Set("x-codex-primary-window-minutes", "300")
		w.Header().Set("x-codex-primary-reset-at", "1800000000")
		model.serve(w, r)
	})
	var observed, completed bool
	caller := app.BridgeCaller{Node: "node-a", Session: "session-a", Limits: func(_ context.Context, windows []*apppb.LimitWindow) error {
		for _, w := range windows {
			if w.GetKind() == apppb.LimitKind_LIMIT_KIND_FIVE_HOUR && w.GetUsedFraction() == .4 {
				observed = true
			}
		}
		return nil
	}}
	turn := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{bridgeUser("hello")}}
	err := a.Serve(realCtx(t), caller, engineTestProvider(t, a), turn, func(e *apppb.BridgeEvent) error {
		if e.GetStop().GetReason() == apppb.BridgeStopReason_BRIDGE_STOP_REASON_END {
			completed = true
		}
		return nil
	})
	if err != nil || !completed || !observed {
		t.Fatalf("completed %t, observed %t, error %v", completed, observed, err)
	}
}
