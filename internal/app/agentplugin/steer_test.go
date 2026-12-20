package agentplugin

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app"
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
	w.writing <- struct{}{}
	return w.Writer.Write(b)
}

func TestSteerCancellationUnblocksStalledPlugin(t *testing.T) {
	for _, phase := range []string{"request", "cancel behind writer"} {
		t.Run(phase, func(t *testing.T) {
			p := startAs(t, "stuck")
			c := p.c
			defer c.abort()
			writing := make(chan struct{}, 4)
			c.w = observedWriter{c.w, writing}
			large := strings.Repeat("x", 2<<20)
			text := large
			var ctx context.Context
			var cancel context.CancelFunc
			if phase == "cancel behind writer" {
				text = "small"
				ctx, cancel = context.WithCancel(t.Context())
			} else {
				ctx, cancel = context.WithTimeout(t.Context(), time.Second)
			}
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- p.Steer(ctx, app.SessionRef{}, app.Prompt{Text: text}) }()
			timeout := time.After(4 * time.Second)
			wait := func(ch <-chan struct{}) {
				t.Helper()
				select {
				case <-ch:
				case <-timeout:
					t.Fatal("stalled plugin did not release steering")
				}
			}
			wait(writing)
			if phase == "cancel behind writer" {
				// The small steer fit. Another call now holds the write lock
				// while the cancellation tries to notify the plugin.
				go func() { _ = c.write(&message{JSONRPC: "2.0", Method: large}) }()
				wait(writing)
				cancel()
			}
			select {
			case err := <-done:
				if err != app.ErrSteerUnconfirmed {
					t.Fatalf("blocked steering returned %v", err)
				}
			case <-timeout:
				t.Fatal("steering cancellation blocked")
			}
			wait(c.done)
		})
	}
}
