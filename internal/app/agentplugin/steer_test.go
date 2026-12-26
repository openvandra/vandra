package agentplugin

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

func TestSteerRequiresPluginReceipt(t *testing.T) {
	for _, tc := range []struct {
		name, fields string
		want         error
	}{
		{"empty object", `,"result":{ }`, nil},
		{"missing", "", app.ErrSteerUnconfirmed},
		{"null", `,"result":null`, app.ErrSteerUnconfirmed},
		{"string", `,"result":"ok"`, app.ErrSteerUnconfirmed},
		{"array", `,"result":[]`, app.ErrSteerUnconfirmed},
		{"other message", `,"result":{"accepted":true}`, app.ErrSteerUnconfirmed},
		{"refusal", `,"error":{"code":-32000,"message":"refused","data":{"kind":"steer_refused"}}`, app.ErrNoTurn},
		{"contradictory", `,"result":{},"error":{"code":-32000,"message":"refused","data":{"kind":"steer_refused"}}`, app.ErrSteerUnconfirmed},
		{"null error", `,"result":{},"error":null`, app.ErrSteerUnconfirmed},
		{"duplicate result", `,"result":false,"result":{}`, app.ErrSteerUnconfirmed},
		{"escaped duplicate", `,"result":null,"res\u0075lt":{}`, app.ErrSteerUnconfirmed},
		{"case alias", `,"Result":{}`, app.ErrSteerUnconfirmed},
		{"duplicate id", `,"id":1,"result":{}`, app.ErrSteerUnconfirmed},
		{"duplicate kind", `,"error":{"code":-32000,"message":"x","data":{"kind":"no_turn","kind":"steer_refused"}}`, app.ErrSteerUnconfirmed},
		{"merged data", `,"error":{"code":-32000,"message":"x","data":{"kind":"no_turn"},"data":{"kind":"steer_refused"}}`, app.ErrSteerUnconfirmed},
		{"merged error", `,"error":{"code":-32000,"message":"x"},"error":{"data":{"kind":"steer_refused"}}`, app.ErrSteerUnconfirmed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request, stdin := io.Pipe()
			stdout, reply := io.Pipe()
			defer func() {
				_ = request.Close()
				_ = reply.Close()
			}()
			c := newConn(stdout, stdin, nil)
			p := &Plugin{c: c}
			go func() { _ = c.run() }()
			done := make(chan error, 1)
			go func() { done <- p.Steer(t.Context(), app.SessionRef{}, app.Prompt{Text: "once"}) }()
			var m message
			if err := json.NewDecoder(request).Decode(&m); err != nil || m.ID == nil {
				t.Fatal("missing steering request")
			}
			if _, err := fmt.Fprintf(reply, "{\"jsonrpc\":\"2.0\",\"id\":%d%s}\n", *m.ID, tc.fields); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				if err != tc.want {
					t.Fatalf("got %v, want %v", err, tc.want)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("steer did not settle")
			}
		})
	}
}

type observedWriter struct {
	io.Writer
	writing chan struct{}
}

func (w observedWriter) Write(b []byte) (int, error) {
	select {
	case w.writing <- struct{}{}:
	default:
	}
	return w.Writer.Write(b)
}

func TestSteerCancellationBehindStalledTurn(t *testing.T) {
	p := startAs(t, "stuck")
	c := p.c
	defer c.abort()
	reaped := afterWait(p)
	writing := make(chan struct{}, 4)
	c.w = observedWriter{c.w, writing}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	steered := make(chan error, 1)
	go func() { steered <- p.Steer(ctx, app.SessionRef{ID: "first"}, app.Prompt{Text: "once"}) }()
	awaitSteer(t, writing)
	other := make(chan error, 1)
	out := &recorded{}
	go func() {
		other <- p.Turn(t.Context(), app.SessionRef{ID: "other"}, app.Prompt{Text: strings.Repeat("x", 2<<20)}, out)
	}()
	awaitSteer(t, writing)
	cancel()
	if err := awaitSteer(t, steered); err != app.ErrSteerUnconfirmed || c.stopped() {
		t.Fatalf("queued cancellation stopped the writer or returned %v", err)
	}
	if err := awaitSteer(t, other); err == nil || !out.submitted || app.RejectedBeforeExecution(err) {
		t.Fatalf("stalled turn treated as safe to replay: %v", err)
	}
	awaitSteer(t, reaped)
}
