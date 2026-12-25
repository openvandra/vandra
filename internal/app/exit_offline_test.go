package app

import (
	"bytes"
	"context"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
)

// An Exit whose Node cannot be reached is told to Claude Code at once,
// before any stream, as an overload it tries again, saying the Exit is
// offline: not waited on, nor cut off mid-response.
func TestAnOfflineExitIsToldAtOnceAsOverloaded(t *testing.T) {
	var logged bytes.Buffer
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	f := exitHost(t)
	asking, _, _, _ := newNodeFixtures(t, withBridges(t))
	asking.stop()
	p := addRouterExit(t, f, asking)
	f.down.Store(true)
	body := `{"model":"synthetic","max_tokens":10,"stream":true,"messages":[{"role":"user","content":"hi"}]}`
	r := httptest.NewRequest("POST", "/v1/messages", strings.NewReader(body))
	w := httptest.NewRecorder()
	front, _ := frontFor("/v1/messages", r)
	start := time.Now()
	front.serve(w, r, []byte(body), func(ctx context.Context, turn *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error {
		watch := bridgeWatch{began: time.Now()}
		err := asking.app.answerBridge(asking.ctx, p, "", turn, func(e *apppb.BridgeEvent) error { watch.saw(e); return send(e) })
		watch.log(ctx, p.GetId(), err)
		return err
	})
	if took := time.Since(start); took > exitRetryLimit/2 {
		t.Errorf("took %v", took)
	}
	if w.Code != 529 || !strings.Contains(w.Body.String(), `"type":"overloaded_error"`) || !strings.Contains(w.Body.String(), "the Exit is offline") {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(logged.String(), "cause=exit_unreachable") {
		t.Errorf("logged %s", logged.String())
	}
}
