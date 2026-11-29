package codex

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCompactStreamsAndResumesTheThread(t *testing.T) {
	for _, order := range []string{"before reply", "after reply"} {
		t.Run(order, func(t *testing.T) {
			a, s := newServer(t)
			rpc, err := a.connect(ctx(t))
			if err != nil {
				t.Fatal(err)
			}
			replied, start := make(chan struct{}), make(chan struct{})
			params := make(chan map[string]any, 1)
			s.compact = func(m message) {
				var p map[string]any
				_ = json.Unmarshal(m.Params, &p)
				params <- p
				if order == "after reply" {
					s.reply(m, map[string]any{})
					close(replied)
					<-start
				}
				item := map[string]any{"type": "contextCompaction", "id": "compact-item"}
				// Keep even an item that beats turn/started.
				s.item("item/started", "compact-turn", item)
				s.notify("turn/started", map[string]any{"turn": map[string]any{"id": "compact-turn"}})
				s.item("item/completed", "compact-turn", item)
				s.done("compact-turn", "completed", "")
				if order == "before reply" {
					s.reply(m, map[string]any{})
				}
			}
			bound := session
			bound.Native, bound.Model, bound.Effort = "existing-thread", "chosen", "high"
			r := &recorder{}
			errc := make(chan error, 1)
			go func() { errc <- a.Compact(ctx(t), bound, r) }()
			if order == "after reply" {
				<-replied
				waitFor(t, func() bool {
					rpc.mu.Lock()
					defer rpc.mu.Unlock()
					return len(rpc.calls) == 0
				})
				close(start)
			}
			if err := <-errc; err != nil {
				t.Fatal(err)
			}
			if p := <-params; len(p) != 1 || p["threadId"] != bound.Native {
				t.Fatalf("compact params %v", p)
			}
			if !slices.Equal(r.live, []string{"compact-item=compaction:", "compact-item=compaction:"}) {
				t.Fatalf("live %q", r.live)
			}
			if r.applied != 0 || len(r.bound) != 0 {
				t.Fatalf("applied %d, bound %q", r.applied, r.bound)
			}
			if got := strings.Join(methodsAfter(s, 0), ","); got != "initialize,account/read,config/read,thread/resume,thread/compact/start" {
				t.Fatalf("methods %s", got)
			}
		})
	}
}

func TestCompactCancellationInterruptsItsTurn(t *testing.T) {
	for _, stage := range []string{"during request", "before started", "running"} {
		t.Run(stage, func(t *testing.T) {
			a, s := newServer(t)
			rpc, err := a.connect(ctx(t))
			if err != nil {
				t.Fatal(err)
			}
			called, reply, start := make(chan struct{}), make(chan struct{}), make(chan struct{})
			s.compact = func(m message) {
				close(called)
				<-reply
				s.reply(m, map[string]any{})
				<-start
				s.notify("turn/started", map[string]any{"turn": map[string]any{"id": "compact-turn"}})
				s.item("item/started", "compact-turn", map[string]any{"type": "contextCompaction", "id": "compact-item"})
				<-s.inter
				s.done("compact-turn", "interrupted", "")
			}
			c, cancel := context.WithCancel(ctx(t))
			defer cancel()
			r := &recorder{}
			if stage == "running" {
				r.onLive = cancel
			}
			errc := make(chan error, 1)
			go func() { errc <- a.Compact(c, session, r) }()
			<-called
			if stage == "during request" {
				cancel()
			}
			close(reply)
			if stage == "before started" {
				waitFor(t, func() bool {
					rpc.mu.Lock()
					defer rpc.mu.Unlock()
					return len(rpc.calls) == 0
				})
				cancel()
			}
			if stage != "running" {
				select {
				case err := <-errc:
					t.Fatalf("returned before learning the turn id: %v", err)
				case <-time.After(20 * time.Millisecond):
				}
			}
			close(start)
			if err := <-errc; !errors.Is(err, context.Canceled) {
				t.Fatalf("got %v", err)
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if len(s.interrupts) == 0 {
				t.Fatal("no interrupt")
			}
			for _, p := range s.interrupts {
				if p["threadId"] != "thr-1" || p["turnId"] != "compact-turn" {
					t.Fatalf("interrupt params %v", p)
				}
			}
		})
	}
}

func TestCompactFailedTurn(t *testing.T) {
	a, s := newServer(t)
	s.compact = func(m message) {
		s.reply(m, map[string]any{})
		s.notify("turn/started", map[string]any{"turn": map[string]any{"id": "compact-turn"}})
		s.done("compact-turn", "failed", "model unavailable")
	}
	if err := a.Compact(ctx(t), session, &recorder{}); err == nil || !strings.Contains(err.Error(), "turn failed: model unavailable") {
		t.Fatalf("failed compaction: %v", err)
	}
}

func TestLeavingCompactionEarlyInterruptsIt(t *testing.T) {
	a, s := newServer(t)
	s.compact = func(m message) {
		s.reply(m, map[string]any{})
		s.notify("turn/started", map[string]any{"turn": map[string]any{"id": "compact-turn"}})
		s.item("item/started", "compact-turn", map[string]any{"type": "contextCompaction", "id": "compact-item"})
		<-s.inter
		s.done("compact-turn", "interrupted", "")
	}
	fail := errors.New("store full")
	if err := a.Compact(ctx(t), session, &recorder{failLive: fail}); !errors.Is(err, fail) {
		t.Fatalf("got %v", err)
	}
	waitFor(t, func() bool { return slices.Contains(methodsAfter(s, 0), "turn/interrupt") })
}

func TestCompactionStartedWaitIsBounded(t *testing.T) {
	a, _ := newServer(t)
	r, err := a.connect(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	msgs, stop := r.subscribe("thr-1", "")
	defer stop()
	c, cancel := context.WithTimeout(ctx(t), 20*time.Millisecond)
	defer cancel()
	if _, _, err := compactionStarted(c, r, msgs); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v", err)
	}
}

func TestCompactionStartedBacklogIsBounded(t *testing.T) {
	a, _ := newServer(t)
	r, err := a.connect(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	msgs := make(chan message, maxThreadBacklog+1)
	for range cap(msgs) {
		msgs <- message{Method: "thread/status/changed"}
	}
	if _, _, err := compactionStarted(ctx(t), r, msgs); err == nil || !strings.Contains(err.Error(), "too many events") {
		t.Fatalf("got %v", err)
	}
}
