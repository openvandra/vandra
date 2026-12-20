package agentplugin

import (
	"context"
	"errors"
	"io"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Bowl42/vandra/internal/apppb"
)

func TestSilentReadForgetsLateReplies(t *testing.T) {
	for _, method := range []string{"transcript", "read", "stream", "stalled stream"} {
		t.Run(method, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := newConn(nil, io.Discard, nil)
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				done := make(chan error, 1)
				in := &apppb.PluginEmpty{}
				go func() {
					if method == "read" || method == "transcript" {
						done <- c.call(ctx, method, in, nil)
						return
					}
					stall := time.Minute
					if method == "stalled stream" {
						stall = 100 * time.Millisecond
					}
					done <- c.stream(ctx, "stream", in, 1, stall, func(*apppb.PluginChunk) error {
						t.Error("late chunk reached reader")
						return nil
					})
				}()
				synctest.Wait()
				id := c.next.Load()
				time.Sleep(2 * time.Second)
				synctest.Wait()
				if len(c.pending) != 0 || len(c.inbound) != 0 {
					t.Error("expired read still registered")
				}
				c.chunk([]byte(`{"stream":"1"}`))
				c.dispatch(&message{ID: &id, Result: []byte("{}")})
				want := context.DeadlineExceeded
				if method == "stalled stream" {
					want = errStalled
				}
				if err := <-done; !errors.Is(err, want) {
					t.Fatalf("late result changed failure: %v", err)
				}
			})
		})
	}
}
