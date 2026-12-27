package agentplugin

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestTranscriptLookupTimeoutIsUnavailable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &Plugin{c: newConn(nil, io.Discard, nil), log: slog.Default()}
		if !p.Transcript(app.SessionRef{}).Unavailable {
			t.Fatal("timed out transcript lookup reported a valid empty path")
		}
	})
}

func TestFinalReplyClosesStreamBeforeLateChunk(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newConn(nil, io.Discard, nil)
		release := make(chan struct{})
		done := make(chan error, 1)
		var chunks int
		go func() {
			done <- c.stream(t.Context(), "stream", &apppb.PluginEmpty{}, 2, time.Minute, func(*apppb.PluginChunk) error {
				chunks++
				<-release
				return nil
			})
		}()
		synctest.Wait()
		id := c.next.Load()
		c.chunk([]byte(`{"stream":"1"}`))
		synctest.Wait()
		c.dispatch(&message{ID: &id, Result: []byte("{}")})
		c.chunk([]byte(`{"stream":"1"}`))
		close(release)
		if err := <-done; err != nil || chunks != 1 {
			t.Fatalf("received %d chunks across final reply: %v", chunks, err)
		}
	})
}

func TestCatalogDeadlineWhilePluginInitializes(t *testing.T) {
	for _, method := range []string{"models", "account-models"} {
		t.Run(method, func(t *testing.T) {
			p := &Plugin{c: newConn(nil, io.Discard, nil)}
			p.mu.Lock()
			defer p.mu.Unlock()
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
			defer cancel()
			done := make(chan error, 1)
			go func() {
				var err error
				if method == "models" {
					_, err = p.Models(ctx)
				} else {
					_, err = p.AccountModels(ctx, "account")
				}
				done <- err
			}()
			select {
			case err := <-done:
				if !errors.Is(err, context.DeadlineExceeded) || p.c.next.Load() != 0 {
					t.Fatalf("read while initializing: %v, requests=%d", err, p.c.next.Load())
				}
			case <-time.After(time.Second):
				t.Fatal("read still waiting for the plugin lock after its deadline")
			}
		})
	}
}

func TestSilentReadForgetsLateReplies(t *testing.T) {
	for _, method := range []string{"transcript", "read", "models", "account-models", "queued account-models", "stream", "stalled stream"} {
		t.Run(method, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := newConn(nil, io.Discard, nil)
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				done := make(chan error, 1)
				in := &apppb.PluginEmpty{}
				if method == "queued account-models" {
					c.writing <- struct{}{}
				}
				go func() {
					if method == "account-models" || method == "queued account-models" {
						p := &Plugin{c: c}
						_, err := p.AccountModels(ctx, "account")
						done <- err
						return
					}
					if method == "read" || method == "transcript" || method == "models" {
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
				if len(c.pending) != 0 || len(c.inbound) != 0 || len(done) == 0 {
					t.Error("expired read still pending")
				}
				if method == "queued account-models" {
					<-c.writing
					synctest.Wait()
				}
				c.chunk([]byte(`{"stream":"1"}`))
				if method == "models" {
					// The old reply arrives while the next read is pending on the same connection.
					var list []*apppb.Model
					var err error
					go func() { list, err = (&Plugin{c: c}).Models(t.Context()) }()
					synctest.Wait()
					next := c.next.Load()
					c.dispatch(&message{ID: &id, Result: []byte(`{"models":[{"id":"a"}]}`)})
					c.dispatch(&message{ID: &next, Result: []byte(`{"models":[{"id":"b"}]}`)})
					synctest.Wait()
					if err != nil || len(list) != 1 || list[0].Id != "b" {
						t.Fatalf("second read: %v, %v", list, err)
					}
				} else {
					c.dispatch(&message{ID: &id, Result: []byte("{}")})
				}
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
