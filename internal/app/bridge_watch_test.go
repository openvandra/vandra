package app

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

// A bridged request that fails is logged with why, as the agent is told
// only "Server error mid-response"; one answered after a refusal another
// route took is not.
func TestABridgedRequestSaysWhyItFailed(t *testing.T) {
	var logged bytes.Buffer
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	failure := func(kind apppb.BridgeErrorKind, msg string) *apppb.BridgeEvent {
		return &apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Error{Error: &apppb.BridgeError{Kind: kind, Message: msg}}}
	}
	stop := &apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Stop{Stop: &apppb.BridgeStop{}}}
	text := &apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Text{Text: "private words"}}

	w := bridgeWatch{began: time.Now()}
	w.saw(failure(apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_REFUSED, "not this model"))
	w.saw(stop)
	w.log(context.Background(), "b1", nil)
	if logged.Len() != 0 {
		t.Fatalf("an answered request logged %q", logged.String())
	}

	w = bridgeWatch{began: time.Now()}
	w.saw(text)
	w.saw(failure(apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_FAILED, `API Error: 500 {"type":"error","error":{"type":"api_error","message":"private"}}`))
	w.log(context.Background(), "b2", nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w = bridgeWatch{began: time.Now()}
	w.log(ctx, "b3", context.Canceled)
	lines := strings.Split(strings.TrimSpace(logged.String()), "\n")
	if len(lines) != 2 ||
		!strings.Contains(lines[0], "bridge=b2 cause=api_error status=500 error_type=api_error kind=failed shown=true") ||
		!strings.Contains(lines[1], "bridge=b3 cause=cancelled shown=false") {
		t.Fatalf("logged %q", lines)
	}
	if strings.Contains(logged.String(), "private") {
		t.Error("the log carries the conversation")
	}
}
