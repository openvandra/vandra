package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

type hookWire struct {
	wire
	onWrite func(ctx context.Context, msg []byte) error
}

func (w *hookWire) write(ctx context.Context, msg []byte) error {
	if w.onWrite != nil {
		if err := w.onWrite(ctx, msg); err != nil {
			return err
		}
	}
	return w.wire.write(ctx, msg)
}

func wrapAgentWire(a *Agent, onWrite func(ctx context.Context, msg []byte) error) {
	base := a.dial
	a.dial = func(ctx context.Context) (wire, error) {
		w, err := base(ctx)
		if err != nil {
			return nil, err
		}
		return &hookWire{wire: w, onWrite: onWrite}, nil
	}
}

type trackingCompactOutput struct {
	*recorder
	failBindTurn error
	boundTurns   []string
	onSubmitted  func()
}

func (o *trackingCompactOutput) Submitted() {
	o.recorder.Submitted()
	if o.onSubmitted != nil {
		o.onSubmitted()
	}
}

func (o *trackingCompactOutput) BindTurn(id string) error {
	o.mu.Lock()
	o.boundTurns = append(o.boundTurns, id)
	err := o.failBindTurn
	o.mu.Unlock()
	return err
}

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
			if got := strings.Join(methodsAfter(s, 0), ","); got != "initialize,account/read,config/read,thread/read,thread/resume,thread/compact/start" {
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
	sub, stop, ok := r.subscribeIfIdle("thr-1", "", 0, false)
	if !ok {
		t.Fatal("subscribeIfIdle failed")
	}
	defer stop()
	c, cancel := context.WithTimeout(ctx(t), 20*time.Millisecond)
	defer cancel()
	if _, _, err := compactionStarted(c, r, sub, 0, true); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v", err)
	}
	if _, _, err := compactionStarted(c, r, sub, 0, false); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("shared got %v", err)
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
	if _, _, err := compactionStarted(ctx(t), r, &threadSub{ch: msgs}, 0, true); err == nil || !strings.Contains(err.Error(), "too many events") {
		t.Fatalf("got %v", err)
	}
	// A pre-call turn/started (gen <= afterGen) must be rejected with errBusy.
	stale := make(chan message, 1)
	stale <- message{Method: "turn/started", Params: json.RawMessage(`{"turn":{"id":"turn-old"}}`), gen: 5}
	if _, _, err := compactionStarted(ctx(t), r, &threadSub{ch: stale}, 5, true); !errors.Is(err, errBusy) {
		t.Fatalf("expected errBusy for pre-call turn/started, got %v", err)
	}
	staleShared := make(chan message, 1)
	staleShared <- message{Method: "turn/started", Params: json.RawMessage(`{"turn":{"id":"turn-old"}}`), gen: 5}
	if _, _, err := compactionStarted(ctx(t), r, &threadSub{ch: staleShared}, 5, false); !errors.Is(err, errBusy) {
		t.Fatalf("expected errBusy for shared pre-call turn/started, got %v", err)
	}
}

func TestCompactProviderSwitchRollbackAndTransportDrop(t *testing.T) {
	provB := &app.Provider{ID: "provB", Name: "Relay B", BaseURL: "https://b.example.invalid/v1", SecretFile: "/synthetic/secret-b"}

	t.Run("cross-provider-handoff-runs-compact-on-fresh-thread", func(t *testing.T) {
		a, s := newServer(t)
		s.threadProviders = map[string]string{"thr-old": "openai"}
		var compactThread string
		s.compact = func(m message) {
			var p map[string]any
			_ = json.Unmarshal(m.Params, &p)
			compactThread, _ = p["threadId"].(string)
			s.reply(m, map[string]any{})
			s.notifyThread(compactThread, "turn/started", map[string]any{"turn": map[string]any{"id": "compact-1"}})
			s.itemOn(compactThread, "item/completed", "compact-1", map[string]any{"type": "contextCompaction", "id": "c-1"})
			s.doneOn(compactThread, "compact-1", "completed", "")
		}
		bound := session
		bound.Native = "thr-old"
		bound.Provider = provB
		r := &recorder{}
		if err := a.Compact(ctx(t), bound, r); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(r.handoffs, []string{"thr-1"}) || compactThread != "thr-1" {
			t.Fatalf("handoffs=%v compactThread=%q", r.handoffs, compactThread)
		}
		if slices.Contains(s.threadMethods, "thread/resume") || slices.Contains(s.threadMethods, "thread/fork") {
			t.Fatalf("unexpected thread methods: %v", s.threadMethods)
		}
	})

	t.Run("rpc-rejection-rolls-back-and-propagates-rollback-error", func(t *testing.T) {
		a, s := newServer(t)
		s.threadProviders = map[string]string{"thr-old": "openai"}
		s.compactError = &rpcError{Code: -32602, Message: "compact rejected"}
		bound := session
		bound.Native = "thr-old"
		bound.Provider = provB
		r := &recorder{failRollback: errors.New("rollback store error")}
		err := a.Compact(ctx(t), bound, r)
		if err == nil || !strings.Contains(err.Error(), "compact rejected") || !strings.Contains(err.Error(), "rollback store error") {
			t.Fatalf("expected joined error with rollback failure, got %v", err)
		}
		if !slices.Equal(r.handoffs, []string{"thr-1"}) || !slices.Equal(r.rollbacks, []string{"thr-old"}) {
			t.Fatalf("handoffs=%v rollbacks=%v", r.handoffs, r.rollbacks)
		}
		if !slices.Contains(s.unsubscribed, "thr-1") {
			t.Fatalf("rejected fresh thread not unloaded: %v", s.unsubscribed)
		}
	})

	t.Run("transport-drop-does-not-rollback", func(t *testing.T) {
		a, s := newServer(t)
		s.threadProviders = map[string]string{"thr-old": "openai"}
		s.compactDrop = true
		bound := session
		bound.Native = "thr-old"
		bound.Provider = provB
		r := &recorder{}
		if err := a.Compact(ctx(t), bound, r); err == nil {
			t.Fatal("expected transport error")
		}
		if !slices.Equal(r.handoffs, []string{"thr-1"}) || len(r.rollbacks) != 0 {
			t.Fatalf("handoffs=%v rollbacks=%v", r.handoffs, r.rollbacks)
		}
	})

	t.Run("pre-call-external-turn-after-subscribe-never-adopted-or-interrupted", func(t *testing.T) {
		a, s := newServer(t)
		s.threadProviders = map[string]string{"thr-old": "openai"}
		compactCalled := false
		s.compact = func(m message) {
			compactCalled = true
			s.reply(m, map[string]any{})
		}
		r := &recorder{}
		r.onBind = func(boundID string) {
			// Simulate external T2 starting and completing between subscribe
			// and thread/compact/start so turn/started(T2) enters msgs first.
			s.notifyThread(boundID, "turn/started", map[string]any{
				"turn": map[string]any{"id": "turn-T2-external", "status": "inProgress"},
			})
			s.doneOn(boundID, "turn-T2-external", "completed", "")
			// Ensure readLoop has routed both notifications before bind returns.
			rpc, _ := a.connect(ctx(t))
			waitFor(t, func() bool {
				_, gen, _ := rpc.activeState(boundID)
				return gen > 0
			})
		}
		bound := session
		bound.Native = "thr-old"
		bound.Provider = provB
		err := a.Compact(ctx(t), bound, r)
		if !errors.Is(err, errBusy) {
			t.Fatalf("expected errBusy when external T2 arrived before compact/start, got %v", err)
		}
		if compactCalled {
			t.Fatal("sent thread/compact/start despite external T2")
		}
		if a.ownsTurn(bound.ID, "thr-1", "turn-T2-external") {
			t.Fatal("external T2 was marked as owned by this session")
		}
		if !slices.Equal(r.rollbacks, []string{"thr-old"}) {
			t.Fatalf("handoff not rolled back on pre-call errBusy: rollbacks=%v", r.rollbacks)
		}
		s.mu.Lock()
		interrupts := slices.Clone(s.interrupts)
		s.mu.Unlock()
		if len(interrupts) != 0 {
			t.Fatalf("sent unexpected turn/interrupt to external T2: %v", interrupts)
		}
	})

	t.Run("writeMu-barrier-external-T2-started-and-completed-sends-zero-bytes-and-rolls-back", func(t *testing.T) {
		a, s := newServer(t)
		s.threadProviders = map[string]string{"thr-old": "openai"}
		compactCalled := false
		s.compact = func(m message) {
			compactCalled = true
			s.reply(m, map[string]any{})
		}
		locked := make(chan string, 1)
		r := &recorder{}
		r.onBind = func(boundID string) {
			conn, err := a.connect(ctx(t))
			if err != nil {
				t.Errorf("connect: %v", err)
				return
			}
			// Hold writeMu right before callIfIdle("thread/compact/start") runs.
			conn.writeMu.Lock()
			locked <- boundID
		}

		bound := session
		bound.Native = "thr-old"
		bound.Provider = provB
		errc := make(chan error, 1)
		go func() { errc <- a.Compact(ctx(t), bound, r) }()

		boundID := <-locked
		conn, err := a.connect(ctx(t))
		if err != nil {
			t.Fatal(err)
		}
		// Wait until callIfIdle has registered its pending call and is blocked on writeMu.
		waitFor(t, func() bool {
			conn.mu.Lock()
			defer conn.mu.Unlock()
			return len(conn.calls) == 1
		})
		// While Compact waits on writeMu, inject external T2 turn/started + completed.
		s.notifyThread(boundID, "turn/started", map[string]any{
			"turn": map[string]any{"id": "turn-T2-external", "status": "inProgress"},
		})
		s.doneOn(boundID, "turn-T2-external", "completed", "")
		waitFor(t, func() bool {
			cur, gen, ok := conn.activeState(boundID)
			return ok && cur == "" && gen > 0
		})
		conn.writeMu.Unlock()

		err = <-errc
		if !errors.Is(err, errBusy) {
			t.Fatalf("expected errBusy under writeMu gate, got %v", err)
		}
		if compactCalled || slices.Contains(methodsAfter(s, 0), "thread/compact/start") {
			t.Fatalf("thread/compact/start was sent despite external T2: methods=%v", methodsAfter(s, 0))
		}
		if !slices.Equal(r.rollbacks, []string{"thr-old"}) {
			t.Fatalf("handoff not rolled back: rollbacks=%v", r.rollbacks)
		}
		if !slices.Contains(s.unsubscribed, boundID) {
			t.Fatalf("fresh thread not unloaded: unsubscribed=%v", s.unsubscribed)
		}
		if a.ownsTurn(bound.ID, boundID, "turn-T2-external") {
			t.Fatal("external T2 was marked as owned")
		}
		s.mu.Lock()
		interrupts := slices.Clone(s.interrupts)
		s.mu.Unlock()
		if len(interrupts) != 0 {
			t.Fatalf("unexpected turn/interrupt: %v", interrupts)
		}
	})

	t.Run("shared-thread-wire-write-barrier-never-adopts-binds-or-interrupts-external-T2", func(t *testing.T) {
		for _, withUserItem := range []bool{true, false} {
			name := "T2-started-and-completed"
			if withUserItem {
				name = "T2-started-with-user-item-and-completed"
			}
			t.Run(name, func(t *testing.T) {
				a, s := newServer(t)
				s.threadProviders = map[string]string{"thr-shared": "openai"}
				entered, release := make(chan struct{}), make(chan struct{})
				wrapAgentWire(a, func(_ context.Context, msg []byte) error {
					if bytes.Contains(msg, []byte(`"thread/compact/start"`)) {
						close(entered)
						<-release
					}
					return nil
				})
				s.compact = func(m message) {
					s.reply(m, map[string]any{})
					s.notifyThread("thr-shared", "turn/started", map[string]any{"turn": map[string]any{"id": "turn-T3-compact", "status": "inProgress"}})
					s.itemOn("thr-shared", "item/started", "turn-T3-compact", map[string]any{"type": "contextCompaction", "id": "c-3"})
					s.itemOn("thr-shared", "item/completed", "turn-T3-compact", map[string]any{"type": "contextCompaction", "id": "c-3"})
					s.doneOn("thr-shared", "turn-T3-compact", "completed", "")
				}

				bound := session
				bound.Native = "thr-shared"
				out := &trackingCompactOutput{recorder: &recorder{}, failBindTurn: errors.New("bind turn failed")}
				errc := make(chan error, 1)
				go func() { errc <- a.Compact(ctx(t), bound, out) }()

				// Pre-write check passed; Compact is now paused inside wire.write
				// before thread/compact/start reaches Codex.
				<-entered
				s.notifyThread("thr-shared", "turn/started", map[string]any{
					"turn": map[string]any{"id": "turn-T2-external", "status": "inProgress"},
				})
				if withUserItem {
					s.itemOn("thr-shared", "item/started", "turn-T2-external", map[string]any{
						"type":    "userMessage",
						"id":      "u-T2",
						"content": []any{map[string]any{"type": "text", "text": "external prompt"}},
					})
				}
				s.doneOn("thr-shared", "turn-T2-external", "completed", "")
				conn, err := a.connect(ctx(t))
				if err != nil {
					t.Fatal(err)
				}
				waitFor(t, func() bool {
					cur, gen, ok := conn.activeState("thr-shared")
					return ok && cur == "" && gen > 0
				})
				close(release)

				err = <-errc
				if !errors.Is(err, errBusy) {
					t.Fatalf("expected errBusy when external T2 raced inside wire.write, got %v", err)
				}
				if a.ownsTurn(bound.ID, "thr-shared", "turn-T2-external") || a.ownsTurn(bound.ID, "thr-shared", "turn-T3-compact") {
					t.Fatal("shared compaction marked a turn as owned")
				}
				out.mu.Lock()
				boundTurns := slices.Clone(out.boundTurns)
				out.mu.Unlock()
				if len(boundTurns) != 0 {
					t.Fatalf("shared compaction called BindTurn: %v", boundTurns)
				}
				s.mu.Lock()
				interrupts := slices.Clone(s.interrupts)
				s.mu.Unlock()
				if len(interrupts) != 0 {
					t.Fatalf("shared compaction sent turn/interrupt: %v", interrupts)
				}
			})
		}
	})

	t.Run("shared-thread-compaction-never-binds-owns-or-interrupts-on-cancel", func(t *testing.T) {
		a, s := newServer(t)
		s.threadProviders = map[string]string{"thr-shared": "openai"}
		s.compact = func(m message) {
			s.reply(m, map[string]any{})
			s.notifyThread("thr-shared", "turn/started", map[string]any{"turn": map[string]any{"id": "turn-compact", "status": "inProgress"}})
			s.itemOn("thr-shared", "item/started", "turn-compact", map[string]any{"type": "contextCompaction", "id": "c-1"})
		}
		c, cancel := context.WithCancel(ctx(t))
		defer cancel()
		out := &trackingCompactOutput{
			recorder:     &recorder{onLive: cancel},
			failBindTurn: errors.New("must not be called"),
		}
		bound := session
		bound.Native = "thr-shared"
		if err := a.Compact(c, bound, out); !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if a.ownsTurn(bound.ID, "thr-shared", "turn-compact") {
			t.Fatal("shared compaction marked turn as owned")
		}
		out.mu.Lock()
		boundTurns := slices.Clone(out.boundTurns)
		out.mu.Unlock()
		if len(boundTurns) != 0 {
			t.Fatalf("shared compaction called BindTurn: %v", boundTurns)
		}
		s.mu.Lock()
		interrupts := slices.Clone(s.interrupts)
		s.mu.Unlock()
		if len(interrupts) != 0 {
			t.Fatalf("shared compaction sent turn/interrupt on cancel: %v", interrupts)
		}
	})

	t.Run("shared-thread-observe-only-refuses-server-requests-and-conflicting-events", func(t *testing.T) {
		cases := []struct {
			name      string
			preReq    bool
			subagent  bool
			reqID     string
			expectErr bool
			emit      func(s *server, respCh chan<- <-chan message)
		}{
			{
				name:      "post-confirm-tool-call-same-turn",
				reqID:     "101",
				expectErr: true,
				emit: func(s *server, respCh chan<- <-chan message) {
					respCh <- s.request("101", "item/tool/call", map[string]any{
						"turnId":    "turn-T2",
						"callId":    "call-1",
						"namespace": "vandra",
						"tool":      "echo",
						"arguments": map[string]any{"text": "hi"},
					})
				},
			},
			{
				name:      "post-confirm-tool-call-other-turn",
				reqID:     "102",
				expectErr: true,
				emit: func(s *server, respCh chan<- <-chan message) {
					respCh <- s.request("102", "item/tool/call", map[string]any{
						"turnId":    "turn-other",
						"callId":    "call-2",
						"namespace": "vandra",
						"tool":      "echo",
						"arguments": map[string]any{"text": "hi"},
					})
				},
			},
			{
				name:      "post-confirm-subagent-tool-call",
				subagent:  true,
				reqID:     "105",
				expectErr: true,
				emit: func(s *server, respCh chan<- <-chan message) {
					respCh <- s.requestThread("thr-child", "105", "item/tool/call", map[string]any{
						"turnId":    "turn-sub",
						"callId":    "call-sub",
						"namespace": "vandra",
						"tool":      "echo",
						"arguments": map[string]any{"text": "hi"},
					})
				},
			},
			{
				name:      "post-confirm-approval-request",
				reqID:     "103",
				expectErr: true,
				emit: func(s *server, respCh chan<- <-chan message) {
					respCh <- s.request("103", "item/commandExecution/requestApproval", map[string]any{
						"turnId":         "turn-T2",
						"itemId":         "cmd-1",
						"command":        "ls",
						"cwd":            "/w",
						"reason":         "list",
						"commandActions": []any{map[string]any{"command": "ls"}},
					})
				},
			},
			{
				name: "post-confirm-conflicting-turn-started",
				emit: func(s *server, _ chan<- <-chan message) {
					s.notifyThread("thr-shared", "turn/started", map[string]any{
						"turn": map[string]any{"id": "turn-T3-conflict", "status": "inProgress"},
					})
				},
			},
			{
				name: "post-confirm-non-compaction-item",
				emit: func(s *server, _ chan<- <-chan message) {
					s.itemOn("thr-shared", "item/started", "turn-T2", map[string]any{
						"type": "agentMessage",
						"id":   "m-1",
						"text": "not compaction",
					})
				},
			},
			{
				name:      "pre-confirm-server-request",
				preReq:    true,
				reqID:     "104",
				expectErr: true,
				emit: func(s *server, respCh chan<- <-chan message) {
					respCh <- s.request("104", "item/commandExecution/requestApproval", map[string]any{
						"turnId":  "turn-T2",
						"itemId":  "cmd-pre",
						"command": "ls",
						"cwd":     "/w",
					})
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				a, s := newServer(t)
				s.threadProviders = map[string]string{"thr-shared": "openai"}
				if tc.subagent {
					conn, err := a.connect(ctx(t))
					if err != nil {
						t.Fatal(err)
					}
					s.notifyThread("thr-shared", "item/started", map[string]any{
						"turnId": "turn-prev",
						"item": map[string]any{
							"type":              "collabAgentToolCall",
							"senderThreadId":    "thr-shared",
							"receiverThreadIds": []any{"thr-child"},
						},
					})
					waitFor(t, func() bool {
						conn.mu.Lock()
						defer conn.mu.Unlock()
						return conn.parents["thr-child"] == "thr-shared"
					})
				}
				respCh := make(chan (<-chan message), 1)
				s.compact = func(m message) {
					s.reply(m, map[string]any{})
					s.notifyThread("thr-shared", "turn/started", map[string]any{
						"turn": map[string]any{"id": "turn-T2", "status": "inProgress"},
					})
					if !tc.preReq {
						s.itemOn("thr-shared", "item/started", "turn-T2", map[string]any{
							"type": "contextCompaction",
							"id":   "c-2",
						})
					}
					tc.emit(s, respCh)
				}

				out := &trackingCompactOutput{
					recorder: &recorder{
						reply: &app.Answer{Option: optionStop, Message: "stop it"},
						call: func(context.Context, string, json.RawMessage) (string, error) {
							return "should-never-run", nil
						},
					},
					failBindTurn: errors.New("must not bind"),
				}
				bound := session
				bound.Native = "thr-shared"
				bound.Tools = []app.Tool{{Name: "echo", Description: "synthetic tool", Schema: json.RawMessage(`{"type":"object"}`)}}

				err := a.Compact(ctx(t), bound, out)
				if !errors.Is(err, errBusy) {
					t.Fatalf("expected errBusy, got %v", err)
				}
				if tc.expectErr {
					ch := <-respCh
					select {
					case ans := <-ch:
						if ans.Error == nil || !strings.Contains(ans.Error.Message, "unexpected request during shared compaction") {
							t.Fatalf("expected protocol JSON-RPC error response, got result=%s err=%+v", string(ans.Result), ans.Error)
						}
					case <-ctx(t).Done():
						t.Fatal("server request received no JSON-RPC error response")
					}
					if got := s.replyCount(tc.reqID); got != 1 {
						t.Fatalf("request %s received %d responses, want 1", tc.reqID, got)
					}
				}
				out.mu.Lock()
				asked := len(out.asked)
				calls := len(out.calls)
				boundTurns := slices.Clone(out.boundTurns)
				out.mu.Unlock()
				if asked != 0 || calls != 0 || len(boundTurns) != 0 {
					t.Fatalf("shared compaction triggered side effects: asked=%d calls=%d boundTurns=%v", asked, calls, boundTurns)
				}
				s.mu.Lock()
				steers := len(s.steers)
				interrupts := len(s.interrupts)
				answers := slices.Clone(s.answers)
				s.mu.Unlock()
				if steers != 0 || interrupts != 0 {
					t.Fatalf("shared compaction sent steer=%d interrupt=%d", steers, interrupts)
				}
				for _, ans := range answers {
					if strings.Contains(ans, "cancel") || strings.Contains(ans, "accept") || strings.Contains(ans, "decline") {
						t.Fatalf("shared compaction sent approval decision: %v", answers)
					}
				}
			})
		}
	})

	t.Run("shared-thread-pre-send-server-request-gets-exact-error-and-sends-zero-bytes", func(t *testing.T) {
		t.Run("before-callIfIdle", func(t *testing.T) {
			a, s := newServer(t)
			s.threadProviders = map[string]string{"thr-shared": "openai"}
			var compactWrites atomic.Int64
			wrapAgentWire(a, func(_ context.Context, msg []byte) error {
				if bytes.Contains(msg, []byte(`"thread/compact/start"`)) {
					compactWrites.Add(1)
				}
				return nil
			})
			var ans message
			out := &trackingCompactOutput{
				recorder: &recorder{
					reply: &app.Answer{Option: optionStop, Message: "stop it"},
					call: func(context.Context, string, json.RawMessage) (string, error) {
						return "should-never-run", nil
					},
				},
				failBindTurn: errors.New("must not bind"),
				onSubmitted: func() {
					respCh := s.requestThread("thr-shared", "201", "item/tool/call", map[string]any{
						"turnId":    "turn-ext",
						"callId":    "call-pre",
						"namespace": "vandra",
						"tool":      "echo",
						"arguments": map[string]any{"text": "hi"},
					})
					select {
					case ans = <-respCh:
					case <-ctx(t).Done():
						t.Error("pre-send server request received no JSON-RPC error response")
					}
				},
			}
			bound := session
			bound.Native = "thr-shared"
			bound.Tools = []app.Tool{{Name: "echo", Description: "synthetic tool", Schema: json.RawMessage(`{"type":"object"}`)}}

			err := a.Compact(ctx(t), bound, out)
			if !errors.Is(err, errBusy) || !isUnsent(err) {
				t.Fatalf("expected unsent errBusy, got %v", err)
			}
			if compactWrites.Load() != 0 {
				t.Fatalf("wrote %d thread/compact/start frames despite pre-send request", compactWrites.Load())
			}
			if ans.Error == nil || !strings.Contains(ans.Error.Message, "unexpected request during shared compaction") {
				t.Fatalf("expected protocol JSON-RPC error response, got result=%s err=%+v", string(ans.Result), ans.Error)
			}
			if got := s.replyCount("201"); got != 1 {
				t.Fatalf("request 201 received %d responses, want 1", got)
			}
			out.mu.Lock()
			asked, calls, boundTurns := len(out.asked), len(out.calls), slices.Clone(out.boundTurns)
			out.mu.Unlock()
			if asked != 0 || calls != 0 || len(boundTurns) != 0 {
				t.Fatalf("pre-send shared compaction triggered side effects: asked=%d calls=%d boundTurns=%v", asked, calls, boundTurns)
			}
			s.mu.Lock()
			steers, interrupts := len(s.steers), len(s.interrupts)
			s.mu.Unlock()
			if steers != 0 || interrupts != 0 {
				t.Fatalf("pre-send shared compaction sent steer=%d interrupt=%d", steers, interrupts)
			}
		})

		t.Run("while-waiting-on-writeMu", func(t *testing.T) {
			a, s := newServer(t)
			s.threadProviders = map[string]string{"thr-shared": "openai"}
			var compactWrites atomic.Int64
			wrapAgentWire(a, func(_ context.Context, msg []byte) error {
				if bytes.Contains(msg, []byte(`"thread/compact/start"`)) {
					compactWrites.Add(1)
				}
				return nil
			})
			locked := make(chan struct{}, 1)
			out := &trackingCompactOutput{
				recorder: &recorder{
					reply: &app.Answer{Option: optionStop, Message: "stop it"},
					call: func(context.Context, string, json.RawMessage) (string, error) {
						return "should-never-run", nil
					},
				},
				failBindTurn: errors.New("must not bind"),
				onSubmitted: func() {
					conn, err := a.connect(ctx(t))
					if err != nil {
						t.Errorf("connect: %v", err)
						return
					}
					conn.writeMu.Lock()
					locked <- struct{}{}
				},
			}
			bound := session
			bound.Native = "thr-shared"
			errc := make(chan error, 1)
			go func() { errc <- a.Compact(ctx(t), bound, out) }()

			<-locked
			conn, err := a.connect(ctx(t))
			if err != nil {
				t.Fatal(err)
			}
			waitFor(t, func() bool {
				conn.mu.Lock()
				defer conn.mu.Unlock()
				return len(conn.calls) == 1
			})
			respCh := s.requestThread("thr-shared", "202", "item/commandExecution/requestApproval", map[string]any{
				"turnId":  "turn-ext",
				"itemId":  "cmd-pre",
				"command": "ls",
				"cwd":     "/w",
			})
			waitFor(t, func() bool {
				conn.mu.Lock()
				defer conn.mu.Unlock()
				sub := conn.threads["thr-shared"]
				return sub != nil && sub.rejected
			})
			conn.writeMu.Unlock()

			err = <-errc
			if !errors.Is(err, errBusy) || !isUnsent(err) {
				t.Fatalf("expected unsent errBusy, got %v", err)
			}
			if compactWrites.Load() != 0 {
				t.Fatalf("wrote %d thread/compact/start frames despite writeMu-window request", compactWrites.Load())
			}
			select {
			case ans := <-respCh:
				if ans.Error == nil || !strings.Contains(ans.Error.Message, "unexpected request during shared compaction") {
					t.Fatalf("expected protocol JSON-RPC error response, got result=%s err=%+v", string(ans.Result), ans.Error)
				}
			case <-ctx(t).Done():
				t.Fatal("writeMu-window server request received no JSON-RPC error response")
			}
			if got := s.replyCount("202"); got != 1 {
				t.Fatalf("request 202 received %d responses, want 1", got)
			}
		})

		t.Run("checkCompactIdle-rejects-after-router-refusal", func(t *testing.T) {
			a, s := newServer(t)
			conn, err := a.connect(ctx(t))
			if err != nil {
				t.Fatal(err)
			}
			sub, stop, ok := conn.subscribeIfIdle("thr-shared", "", 0, true)
			if !ok {
				t.Fatal("subscribeIfIdle failed")
			}
			defer stop()
			respCh := s.requestThread("thr-shared", "203", "item/commandExecution/requestApproval", map[string]any{
				"turnId":  "turn-ext",
				"itemId":  "cmd-pre",
				"command": "ls",
				"cwd":     "/w",
			})
			select {
			case ans := <-respCh:
				if ans.Error == nil || !strings.Contains(ans.Error.Message, "unexpected request during shared compaction") {
					t.Fatalf("expected protocol JSON-RPC error response, got result=%s err=%+v", string(ans.Result), ans.Error)
				}
			case <-ctx(t).Done():
				t.Fatal("server request received no JSON-RPC error response")
			}
			if got := s.replyCount("203"); got != 1 {
				t.Fatalf("request 203 received %d responses, want 1", got)
			}
			if err := checkCompactIdle(conn, "thr-shared", 0, sub); !errors.Is(err, errBusy) {
				t.Fatalf("expected checkCompactIdle to return errBusy, got %v", err)
			}
		})
	})

	t.Run("shared-thread-two-requests-before-empty-reply-each-get-exact-error", func(t *testing.T) {
		a, s := newServer(t)
		s.threadProviders = map[string]string{"thr-shared": "openai"}
		ans1Ch := make(chan message, 1)
		ans2Ch := make(chan message, 1)
		s.compact = func(m message) {
			s.notifyThread("thr-shared", "turn/started", map[string]any{
				"turn": map[string]any{"id": "turn-T2", "status": "inProgress"},
			})
			s.itemOn("thr-shared", "item/started", "turn-T2", map[string]any{
				"type": "contextCompaction",
				"id":   "c-2",
			})
			resp1 := s.requestThread("thr-shared", "301", "item/tool/call", map[string]any{
				"turnId":    "turn-T2",
				"callId":    "call-1",
				"namespace": "vandra",
				"tool":      "echo",
				"arguments": map[string]any{"text": "first"},
			})
			resp2 := s.requestThread("thr-shared", "302", "item/commandExecution/requestApproval", map[string]any{
				"turnId":         "turn-T2",
				"itemId":         "cmd-2",
				"command":        "ls",
				"cwd":            "/w",
				"reason":         "list",
				"commandActions": []any{map[string]any{"command": "ls"}},
			})
			// Confirm readLoop has processed and answered both requests before
			// replying {} to thread/compact/start.
			select {
			case ans := <-resp1:
				ans1Ch <- ans
			case <-ctx(t).Done():
				t.Error("first server request received no JSON-RPC error response")
				return
			}
			select {
			case ans := <-resp2:
				ans2Ch <- ans
			case <-ctx(t).Done():
				t.Error("second server request received no JSON-RPC error response")
				return
			}
			s.reply(m, map[string]any{})
		}

		out := &trackingCompactOutput{
			recorder: &recorder{
				reply: &app.Answer{Option: optionStop, Message: "stop it"},
				call: func(context.Context, string, json.RawMessage) (string, error) {
					return "should-never-run", nil
				},
			},
			failBindTurn: errors.New("must not bind"),
		}
		bound := session
		bound.Native = "thr-shared"
		bound.Tools = []app.Tool{{Name: "echo", Description: "synthetic tool", Schema: json.RawMessage(`{"type":"object"}`)}}

		err := a.Compact(ctx(t), bound, out)
		if !errors.Is(err, errBusy) {
			t.Fatalf("expected errBusy, got %v", err)
		}
		ans1, ans2 := <-ans1Ch, <-ans2Ch
		for id, ans := range map[string]message{"301": ans1, "302": ans2} {
			if ans.Error == nil || !strings.Contains(ans.Error.Message, "unexpected request during shared compaction") {
				t.Fatalf("request %s expected protocol JSON-RPC error response, got result=%s err=%+v", id, string(ans.Result), ans.Error)
			}
			if got := s.replyCount(id); got != 1 {
				t.Fatalf("request %s received %d responses, want 1", id, got)
			}
		}
		out.mu.Lock()
		asked, calls, boundTurns := len(out.asked), len(out.calls), slices.Clone(out.boundTurns)
		out.mu.Unlock()
		if asked != 0 || calls != 0 || len(boundTurns) != 0 {
			t.Fatalf("shared compaction triggered side effects: asked=%d calls=%d boundTurns=%v", asked, calls, boundTurns)
		}
		s.mu.Lock()
		steers := len(s.steers)
		interrupts := len(s.interrupts)
		answers := slices.Clone(s.answers)
		s.mu.Unlock()
		if steers != 0 || interrupts != 0 {
			t.Fatalf("shared compaction sent steer=%d interrupt=%d", steers, interrupts)
		}
		for _, ans := range answers {
			if strings.Contains(ans, "cancel") || strings.Contains(ans, "accept") || strings.Contains(ans, "decline") {
				t.Fatalf("shared compaction sent approval decision: %v", answers)
			}
		}
	})

	t.Run("shared-thread-withheld-start-reply-aborts-immediately-on-request-and-keeps-connection-healthy", func(t *testing.T) {
		a, s := newServer(t)
		s.threadProviders = map[string]string{"thr-shared": "openai"}
		ans1Ch := make(chan message, 1)
		ans2Ch := make(chan message, 1)
		releaseReply := make(chan struct{})
		replySent := make(chan struct{})
		s.compact = func(m message) {
			s.notifyThread("thr-shared", "turn/started", map[string]any{
				"turn": map[string]any{"id": "turn-T2", "status": "inProgress"},
			})
			resp1 := s.requestThread("thr-shared", "301", "item/tool/call", map[string]any{
				"turnId":    "turn-T2",
				"callId":    "call-1",
				"namespace": "vandra",
				"tool":      "echo",
				"arguments": map[string]any{"text": "first"},
			})
			resp2 := s.requestThread("thr-shared", "302", "item/tool/call", map[string]any{
				"turnId":    "turn-T2",
				"callId":    "call-2",
				"namespace": "vandra",
				"tool":      "echo",
				"arguments": map[string]any{"text": "second"},
			})
			select {
			case ans := <-resp1:
				ans1Ch <- ans
			case <-ctx(t).Done():
				t.Error("request 301 received no JSON-RPC error response")
				return
			}
			select {
			case ans := <-resp2:
				ans2Ch <- ans
			case <-ctx(t).Done():
				t.Error("request 302 received no JSON-RPC error response")
				return
			}
			// Deliberately withhold the compact/start reply until Compact has
			// already returned errBusy.
			<-releaseReply
			s.reply(m, map[string]any{})
			close(replySent)
		}

		out := &trackingCompactOutput{
			recorder: &recorder{
				reply: &app.Answer{Option: optionStop, Message: "stop it"},
				call: func(context.Context, string, json.RawMessage) (string, error) {
					return "should-never-run", nil
				},
			},
			failBindTurn: errors.New("must not bind"),
		}
		bound := session
		bound.Native = "thr-shared"
		bound.Tools = []app.Tool{{Name: "echo", Description: "synthetic tool", Schema: json.RawMessage(`{"type":"object"}`)}}

		errc := make(chan error, 1)
		start := time.Now()
		go func() { errc <- a.Compact(ctx(t), bound, out) }()

		var err error
		select {
		case err = <-errc:
		case <-time.After(3 * time.Second):
			close(releaseReply)
			t.Fatal("Compact blocked waiting for withheld compact/start reply instead of aborting on rejectedCh")
		}
		if time.Since(start) >= startTimeout/2 {
			t.Fatalf("Compact took too long (%v) when compact/start reply was withheld", time.Since(start))
		}
		if !errors.Is(err, errBusy) || isUnsent(err) {
			t.Fatalf("expected non-unsent errBusy, got %v (unsent=%v)", err, isUnsent(err))
		}
		ans1, ans2 := <-ans1Ch, <-ans2Ch
		for id, ans := range map[string]message{"301": ans1, "302": ans2} {
			if ans.Error == nil || !strings.Contains(ans.Error.Message, "unexpected request during shared compaction") {
				t.Fatalf("request %s expected protocol JSON-RPC error response, got result=%s err=%+v", id, string(ans.Result), ans.Error)
			}
			if got := s.replyCount(id); got != 1 {
				t.Fatalf("request %s received %d responses, want 1", id, got)
			}
		}

		// A follow-up tool call arriving after early unsubscribe must still
		// receive the shared-compaction protocol error rather than toolReply.
		resp3 := s.requestThread("thr-shared", "303", "item/tool/call", map[string]any{
			"turnId":    "turn-T2",
			"callId":    "call-3",
			"namespace": "vandra",
			"tool":      "echo",
			"arguments": map[string]any{"text": "follow-up"},
		})
		select {
		case ans3 := <-resp3:
			if ans3.Error == nil || !strings.Contains(ans3.Error.Message, "unexpected request during shared compaction") {
				t.Fatalf("request 303 expected protocol JSON-RPC error response, got result=%s err=%+v", string(ans3.Result), ans3.Error)
			}
		case <-ctx(t).Done():
			t.Fatal("follow-up request 303 received no JSON-RPC error response")
		}
		if got := s.replyCount("303"); got != 1 {
			t.Fatalf("request 303 received %d responses, want 1", got)
		}

		conn, err := a.connect(ctx(t))
		if err != nil {
			t.Fatal(err)
		}
		conn.mu.Lock()
		pendingCalls := len(conn.calls)
		conn.mu.Unlock()
		if pendingCalls != 0 {
			t.Fatalf("leaked %d pending rpc call(s) after early abort", pendingCalls)
		}

		// Release the late compact/start reply and verify the connection stays
		// healthy for subsequent RPCs and cleans up rejectedShared on idle.
		close(releaseReply)
		<-replySent
		s.doneOn("thr-shared", "turn-T2", "completed", "")
		waitFor(t, func() bool {
			conn.mu.Lock()
			defer conn.mu.Unlock()
			_, kept := conn.rejectedShared["thr-shared"]
			return !kept
		})
		var cfg map[string]any
		if err := conn.call(ctx(t), "config/read", map[string]any{}, &cfg); err != nil {
			t.Fatalf("subsequent RPC failed after late compact/start reply: %v", err)
		}
		conn.mu.Lock()
		pendingCalls = len(conn.calls)
		conn.mu.Unlock()
		if pendingCalls != 0 {
			t.Fatalf("leaked %d pending rpc call(s) after subsequent call", pendingCalls)
		}

		out.mu.Lock()
		asked, calls, boundTurns := len(out.asked), len(out.calls), slices.Clone(out.boundTurns)
		out.mu.Unlock()
		if asked != 0 || calls != 0 || len(boundTurns) != 0 {
			t.Fatalf("shared compaction triggered side effects: asked=%d calls=%d boundTurns=%v", asked, calls, boundTurns)
		}
		s.mu.Lock()
		steers := len(s.steers)
		interrupts := len(s.interrupts)
		answers := slices.Clone(s.answers)
		s.mu.Unlock()
		if steers != 0 || interrupts != 0 {
			t.Fatalf("shared compaction sent steer=%d interrupt=%d", steers, interrupts)
		}
		for _, ans := range answers {
			if strings.Contains(ans, "cancel") || strings.Contains(ans, "accept") || strings.Contains(ans, "decline") {
				t.Fatalf("shared compaction sent approval decision: %v", answers)
			}
		}
	})

	t.Run("shared-thread-rpc-error-after-request-still-returns-errBusy", func(t *testing.T) {
		for _, tc := range []struct {
			name            string
			waitBeforeError bool
		}{
			{name: "after-confirmed-dual-requests", waitBeforeError: true},
			{name: "back-to-back-requests-and-rpc-error", waitBeforeError: false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				a, s := newServer(t)
				s.threadProviders = map[string]string{"thr-shared": "openai"}
				ans1Ch := make(chan message, 1)
				ans2Ch := make(chan message, 1)
				s.compact = func(m message) {
					s.notifyThread("thr-shared", "turn/started", map[string]any{
						"turn": map[string]any{"id": "turn-T2", "status": "inProgress"},
					})
					resp1 := s.requestThread("thr-shared", "301", "item/tool/call", map[string]any{
						"turnId":    "turn-T2",
						"callId":    "call-1",
						"namespace": "vandra",
						"tool":      "echo",
						"arguments": map[string]any{"text": "first"},
					})
					resp2 := s.requestThread("thr-shared", "302", "item/commandExecution/requestApproval", map[string]any{
						"turnId":         "turn-T2",
						"itemId":         "cmd-2",
						"command":        "ls",
						"cwd":            "/w",
						"reason":         "list",
						"commandActions": []any{map[string]any{"command": "ls"}},
					})
					if !tc.waitBeforeError {
						s.send(map[string]any{
							"id":    m.ID,
							"error": &rpcError{Code: -32603, Message: "compact rejected after request"},
						})
					}
					select {
					case ans := <-resp1:
						ans1Ch <- ans
					case <-ctx(t).Done():
						t.Error("request 301 received no JSON-RPC error response")
						return
					}
					select {
					case ans := <-resp2:
						ans2Ch <- ans
					case <-ctx(t).Done():
						t.Error("request 302 received no JSON-RPC error response")
						return
					}
					if tc.waitBeforeError {
						s.send(map[string]any{
							"id":    m.ID,
							"error": &rpcError{Code: -32603, Message: "compact rejected after request"},
						})
					}
				}

				out := &trackingCompactOutput{
					recorder: &recorder{
						reply: &app.Answer{Option: optionStop, Message: "stop it"},
						call: func(context.Context, string, json.RawMessage) (string, error) {
							return "should-never-run", nil
						},
					},
					failBindTurn: errors.New("must not bind"),
				}
				bound := session
				bound.Native = "thr-shared"
				bound.Tools = []app.Tool{{Name: "echo", Description: "synthetic tool", Schema: json.RawMessage(`{"type":"object"}`)}}

				err := a.Compact(ctx(t), bound, out)
				if !errors.Is(err, errBusy) || isUnsent(err) || isRPCRejection(err) {
					t.Fatalf("expected non-unsent errBusy (not RPC error), got %v (unsent=%v rpc=%v)", err, isUnsent(err), isRPCRejection(err))
				}
				ans1, ans2 := <-ans1Ch, <-ans2Ch
				for id, ans := range map[string]message{"301": ans1, "302": ans2} {
					if ans.Error == nil || !strings.Contains(ans.Error.Message, "unexpected request during shared compaction") {
						t.Fatalf("request %s expected protocol JSON-RPC error response, got result=%s err=%+v", id, string(ans.Result), ans.Error)
					}
					if got := s.replyCount(id); got != 1 {
						t.Fatalf("request %s received %d responses, want 1", id, got)
					}
				}

				conn, err := a.connect(ctx(t))
				if err != nil {
					t.Fatal(err)
				}
				var cfg map[string]any
				if err := conn.call(ctx(t), "config/read", map[string]any{}, &cfg); err != nil {
					t.Fatalf("subsequent RPC failed: %v", err)
				}
				conn.mu.Lock()
				pendingCalls := len(conn.calls)
				conn.mu.Unlock()
				if pendingCalls != 0 {
					t.Fatalf("leaked %d pending rpc call(s)", pendingCalls)
				}

				out.mu.Lock()
				asked, calls, boundTurns := len(out.asked), len(out.calls), slices.Clone(out.boundTurns)
				out.mu.Unlock()
				if asked != 0 || calls != 0 || len(boundTurns) != 0 {
					t.Fatalf("shared compaction triggered side effects: asked=%d calls=%d boundTurns=%v", asked, calls, boundTurns)
				}
				s.mu.Lock()
				steers := len(s.steers)
				interrupts := len(s.interrupts)
				answers := slices.Clone(s.answers)
				s.mu.Unlock()
				if steers != 0 || interrupts != 0 {
					t.Fatalf("shared compaction sent steer=%d interrupt=%d", steers, interrupts)
				}
				for _, ans := range answers {
					if strings.Contains(ans, "cancel") || strings.Contains(ans, "accept") || strings.Contains(ans, "decline") {
						t.Fatalf("shared compaction sent approval decision: %v", answers)
					}
				}
			})
		}
	})

	t.Run("shared-thread-rejected-blocks-parent-turn-delivery-for-self-and-child-while-keeping-parent-and-sibling-working", func(t *testing.T) {
		a, s := newServer(t)
		s.threadProviders = map[string]string{"thr-parent": "openai", "thr-shared": "openai"}
		conn, err := a.connect(ctx(t))
		if err != nil {
			t.Fatal(err)
		}

		// Start an active normal Turn on parent thread P so P holds a live
		// subscription that would execute out.Call for any delivered tool call.
		outP := &recorder{
			reply: &app.Answer{Option: optionStop, Message: "stop"},
			call: func(_ context.Context, name string, args json.RawMessage) (string, error) {
				return "ok:" + name + ":" + string(args), nil
			},
		}
		parentSession := session
		parentSession.ID = "sess-parent"
		parentSession.Native = "thr-parent"
		parentSession.Tools = []app.Tool{{Name: "echo", Description: "synthetic tool", Schema: json.RawMessage(`{"type":"object"}`)}}
		parentErrCh := make(chan error, 1)
		go func() {
			parentErrCh <- a.Turn(ctx(t), parentSession, app.Prompt{Text: "stubborn"}, outP)
		}()

		var parentTurnID string
		waitFor(t, func() bool {
			conn.mu.Lock()
			defer conn.mu.Unlock()
			parentTurnID = conn.active["thr-parent"]
			return conn.threads["thr-parent"] != nil && parentTurnID != ""
		})

		// Register P -> {S, B} and S -> C via collabAgentToolCall adoption.
		s.notifyThread("thr-parent", "item/started", map[string]any{
			"turnId": parentTurnID,
			"item": map[string]any{
				"type":              "collabAgentToolCall",
				"senderThreadId":    "thr-parent",
				"receiverThreadIds": []any{"thr-shared", "thr-sibling"},
			},
		})
		s.notifyThread("thr-shared", "item/started", map[string]any{
			"turnId": "turn-prev-S",
			"item": map[string]any{
				"type":              "collabAgentToolCall",
				"senderThreadId":    "thr-shared",
				"receiverThreadIds": []any{"thr-child"},
			},
		})
		waitFor(t, func() bool {
			conn.mu.Lock()
			defer conn.mu.Unlock()
			return conn.parents["thr-shared"] == "thr-parent" &&
				conn.parents["thr-sibling"] == "thr-parent" &&
				conn.parents["thr-child"] == "thr-shared"
		})

		// Shared compact on S rejects 301, returns errBusy, and unsubscribes S
		// while rejectedShared[S] remains active.
		ans301Ch := make(chan message, 1)
		s.compact = func(m message) {
			s.notifyThread("thr-shared", "turn/started", map[string]any{
				"turn": map[string]any{"id": "turn-S", "status": "inProgress"},
			})
			resp := s.requestThread("thr-shared", "301", "item/tool/call", map[string]any{
				"turnId":    "turn-S",
				"callId":    "call-301",
				"namespace": "vandra",
				"tool":      "echo",
				"arguments": map[string]any{"text": "initial"},
			})
			select {
			case ans := <-resp:
				ans301Ch <- ans
			case <-ctx(t).Done():
				t.Error("request 301 received no response")
				return
			}
			s.reply(m, map[string]any{})
		}
		outS := &trackingCompactOutput{
			recorder:     &recorder{},
			failBindTurn: errors.New("must not bind"),
		}
		sharedSession := session
		sharedSession.ID = "sess-shared"
		sharedSession.Native = "thr-shared"
		if err := a.Compact(ctx(t), sharedSession, outS); !errors.Is(err, errBusy) || isUnsent(err) {
			t.Fatalf("expected non-unsent errBusy on S, got %v", err)
		}
		ans301 := <-ans301Ch
		if ans301.Error == nil || !strings.Contains(ans301.Error.Message, "unexpected request during shared compaction") {
			t.Fatalf("request 301 expected protocol error, got result=%s err=%+v", string(ans301.Result), ans301.Error)
		}
		if got := s.replyCount("301"); got != 1 {
			t.Fatalf("request 301 received %d responses, want 1", got)
		}
		waitFor(t, func() bool {
			conn.mu.Lock()
			defer conn.mu.Unlock()
			_, kept := conn.rejectedShared["thr-shared"]
			return conn.threads["thr-shared"] == nil && kept
		})

		// Follow-up tool calls on S (303) and C (304) must stop at rejectedShared[S]
		// and NEVER climb to active parent turn P.
		resp303 := s.requestThread("thr-shared", "303", "item/tool/call", map[string]any{
			"turnId":    "turn-S",
			"callId":    "call-303",
			"namespace": "vandra",
			"tool":      "echo",
			"arguments": map[string]any{"text": "from-S"},
		})
		resp304 := s.requestThread("thr-child", "304", "item/tool/call", map[string]any{
			"turnId":    "turn-C",
			"callId":    "call-304",
			"namespace": "vandra",
			"tool":      "echo",
			"arguments": map[string]any{"text": "from-C"},
		})
		for id, ch := range map[string]<-chan message{"303": resp303, "304": resp304} {
			select {
			case ans := <-ch:
				if ans.Error == nil || !strings.Contains(ans.Error.Message, "unexpected request during shared compaction") {
					t.Fatalf("request %s expected protocol error, got result=%s err=%+v", id, string(ans.Result), ans.Error)
				}
			case <-ctx(t).Done():
				t.Fatalf("request %s received no response", id)
			}
			if got := s.replyCount(id); got != 1 {
				t.Fatalf("request %s received %d responses, want 1", id, got)
			}
		}
		outP.mu.Lock()
		askedBefore, callsBefore := len(outP.asked), len(outP.calls)
		outP.mu.Unlock()
		if askedBefore != 0 || callsBefore != 0 {
			t.Fatalf("rejected S/C requests leaked to parent P: asked=%d calls=%d", askedBefore, callsBefore)
		}

		// P's own tool call (305) and normal sibling B's tool call (306) must
		// still route to P and execute normally.
		resp305 := s.requestThread("thr-parent", "305", "item/tool/call", map[string]any{
			"turnId":    parentTurnID,
			"callId":    "call-305",
			"namespace": "vandra",
			"tool":      "echo",
			"arguments": map[string]any{"text": "from-P"},
		})
		resp306 := s.requestThread("thr-sibling", "306", "item/tool/call", map[string]any{
			"turnId":    "turn-B",
			"callId":    "call-306",
			"namespace": "vandra",
			"tool":      "echo",
			"arguments": map[string]any{"text": "from-B"},
		})
		for id, ch := range map[string]<-chan message{"305": resp305, "306": resp306} {
			select {
			case ans := <-ch:
				if ans.Error != nil || !strings.Contains(string(ans.Result), `"success":true`) {
					t.Fatalf("request %s expected successful toolReply, got result=%s err=%+v", id, string(ans.Result), ans.Error)
				}
			case <-ctx(t).Done():
				t.Fatalf("request %s received no response", id)
			}
			if got := s.replyCount(id); got != 1 {
				t.Fatalf("request %s received %d responses, want 1", id, got)
			}
		}
		outP.mu.Lock()
		askedAfter, callsAfter := len(outP.asked), len(outP.calls)
		outP.mu.Unlock()
		if askedAfter != 0 || callsAfter != 2 {
			t.Fatalf("parent P expected 2 tool calls and 0 asks, got calls=%d asked=%d", callsAfter, askedAfter)
		}

		s.doneOn("thr-parent", parentTurnID, "completed", "")
		if err := <-parentErrCh; err != nil {
			t.Fatalf("parent Turn failed: %v", err)
		}
	})

	t.Run("shared-thread-terminal-before-stop-clears-rejectedShared", func(t *testing.T) {
		a, s := newServer(t)
		conn, err := a.connect(ctx(t))
		if err != nil {
			t.Fatal(err)
		}
		sub, stop, ok := conn.subscribeIfIdle("thr-term", "", 0, true)
		if !ok {
			t.Fatal("subscribeIfIdle failed")
		}
		s.notifyThread("thr-term", "turn/started", map[string]any{
			"turn": map[string]any{"id": "turn-T2", "status": "inProgress"},
		})
		resp := s.requestThread("thr-term", "311", "item/tool/call", map[string]any{
			"turnId":    "turn-T2",
			"callId":    "call-311",
			"namespace": "vandra",
			"tool":      "echo",
			"arguments": map[string]any{"text": "hi"},
		})
		select {
		case ans := <-resp:
			if ans.Error == nil || !strings.Contains(ans.Error.Message, "unexpected request during shared compaction") {
				t.Fatalf("expected protocol error, got result=%s err=%+v", string(ans.Result), ans.Error)
			}
		case <-ctx(t).Done():
			t.Fatal("request 311 received no response")
		}
		// Turn finishes before stop() runs.
		s.doneOn("thr-term", "turn-T2", "completed", "")
		waitFor(t, func() bool {
			conn.mu.Lock()
			defer conn.mu.Unlock()
			return sub.sawTerminal && conn.active["thr-term"] == ""
		})
		stop()
		conn.mu.Lock()
		_, kept := conn.rejectedShared["thr-term"]
		conn.mu.Unlock()
		if kept {
			t.Fatal("rejectedShared[thr-term] was not cleared by stop() after terminal event")
		}
	})

	t.Run("rejectedShared-overflow-latches-fail-closed-without-evicting-or-blocking-direct-subscribers", func(t *testing.T) {
		a, s := newServer(t)
		conn, err := a.connect(ctx(t))
		if err != nil {
			t.Fatal(err)
		}
		parentMsgs, stopParent := conn.subscribe("thr-parent", "")
		defer stopParent()

		conn.mu.Lock()
		for i := range maxActive {
			conn.rejectedShared["thr-fill-"+strconv.Itoa(i)] = struct{}{}
		}
		conn.parents["thr-overflow"] = "thr-parent"
		conn.mu.Unlock()

		_, stopOverflow, ok := conn.subscribeIfIdle("thr-overflow", "", 0, true)
		if !ok {
			t.Fatal("subscribeIfIdle failed")
		}
		resp401 := s.requestThread("thr-overflow", "401", "item/tool/call", map[string]any{
			"turnId":    "turn-O",
			"callId":    "call-401",
			"namespace": "vandra",
			"tool":      "echo",
			"arguments": map[string]any{"text": "first"},
		})
		select {
		case ans := <-resp401:
			if ans.Error == nil || !strings.Contains(ans.Error.Message, "unexpected request during shared compaction") {
				t.Fatalf("request 401 expected protocol error, got result=%s err=%+v", string(ans.Result), ans.Error)
			}
		case <-ctx(t).Done():
			t.Fatal("request 401 received no response")
		}
		conn.mu.Lock()
		overflow := conn.rejectedSharedOverflow
		count := len(conn.rejectedShared)
		_, keptFirst := conn.rejectedShared["thr-fill-0"]
		conn.mu.Unlock()
		if !overflow || count != maxActive || !keptFirst {
			t.Fatalf("expected fail-closed overflow latch without eviction: overflow=%v count=%d keptFirst=%v", overflow, count, keptFirst)
		}
		stopOverflow()

		// After unsubscribe, unsubscribed thr-overflow must still fail closed
		// (never climb to thr-parent and never fall back to toolReply).
		resp402 := s.requestThread("thr-overflow", "402", "item/tool/call", map[string]any{
			"turnId":    "turn-O",
			"callId":    "call-402",
			"namespace": "vandra",
			"tool":      "echo",
			"arguments": map[string]any{"text": "second"},
		})
		select {
		case ans := <-resp402:
			if ans.Error == nil || !strings.Contains(ans.Error.Message, "unexpected request during shared compaction") {
				t.Fatalf("request 402 expected protocol error under overflow, got result=%s err=%+v", string(ans.Result), ans.Error)
			}
		case <-ctx(t).Done():
			t.Fatal("request 402 received no response")
		}
		if got := s.replyCount("402"); got != 1 {
			t.Fatalf("request 402 received %d responses, want 1", got)
		}
		select {
		case leaked := <-parentMsgs:
			t.Fatalf("overflowed request leaked to parent subscriber: %+v", leaked)
		default:
		}

		// Direct subscriber on thr-parent must still receive its own requests.
		s.requestThread("thr-parent", "403", "item/tool/call", map[string]any{
			"turnId":    "turn-P",
			"callId":    "call-403",
			"namespace": "vandra",
			"tool":      "echo",
			"arguments": map[string]any{"text": "parent"},
		})
		select {
		case got := <-parentMsgs:
			if string(got.ID) != "403" {
				t.Fatalf("expected request 403 on parent subscriber, got %+v", got)
			}
		case <-ctx(t).Done():
			t.Fatal("direct request 403 was not delivered to thr-parent")
		}
	})

	t.Run("callChecked-done-race-prioritizes-errBusy-over-closedErr", func(t *testing.T) {
		a, s := newServer(t)
		s.threadProviders = map[string]string{"thr-shared": "openai"}
		ans321Ch := make(chan message, 1)
		s.compact = func(m message) {
			resp := s.requestThread("thr-shared", "321", "item/tool/call", map[string]any{
				"turnId":    "turn-D",
				"callId":    "call-321",
				"namespace": "vandra",
				"tool":      "echo",
				"arguments": map[string]any{"text": "close"},
			})
			select {
			case ans := <-resp:
				ans321Ch <- ans
			case <-ctx(t).Done():
				t.Error("request 321 received no response")
				return
			}
			_ = s.conn().close()
		}
		bound := session
		bound.Native = "thr-shared"
		err := a.Compact(ctx(t), bound, &trackingCompactOutput{recorder: &recorder{}, failBindTurn: errors.New("must not bind")})
		if !errors.Is(err, errBusy) || errors.Is(err, errClosed) || isUnsent(err) {
			t.Fatalf("expected non-unsent errBusy over errClosed, got %v", err)
		}
		ans321 := <-ans321Ch
		if ans321.Error == nil || !strings.Contains(ans321.Error.Message, "unexpected request during shared compaction") {
			t.Fatalf("request 321 expected protocol error, got result=%s err=%+v", string(ans321.Result), ans321.Error)
		}
	})

	t.Run("maxCalls-full-rolls-back-and-unloads-via-reserved-cleanup-slot", func(t *testing.T) {
		a, s := newServer(t)
		s.threadProviders = map[string]string{"thr-old": "openai"}
		var compactWrites atomic.Int64
		wrapAgentWire(a, func(_ context.Context, msg []byte) error {
			if bytes.Contains(msg, []byte(`"thread/compact/start"`)) {
				compactWrites.Add(1)
			}
			return nil
		})
		r := &recorder{}
		// Keep all maxCalls=16 normal call slots continuously occupied across
		// RollbackHandoff and thread/unsubscribe; reserved cleanup slots must
		// still deliver thread/unsubscribe to the server.
		r.onBind = func(string) {
			conn, err := a.connect(ctx(t))
			if err != nil {
				t.Errorf("connect: %v", err)
				return
			}
			conn.mu.Lock()
			for i := range maxCalls {
				conn.calls[-int64(i+1)] = make(chan message, 1)
			}
			conn.mu.Unlock()
		}
		bound := session
		bound.Native = "thr-old"
		bound.Provider = provB
		err := a.Compact(ctx(t), bound, r)
		if err == nil || !isUnsent(err) || !strings.Contains(err.Error(), "too many requests in flight") {
			t.Fatalf("expected unsent maxCalls error, got %v", err)
		}
		if strings.Contains(err.Error(), "unload handoff thread") {
			t.Fatalf("unexpected unload error when cleanup pool had capacity: %v", err)
		}
		if compactWrites.Load() != 0 {
			t.Fatalf("wrote %d thread/compact/start frames despite maxCalls full", compactWrites.Load())
		}
		if !slices.Equal(r.handoffs, []string{"thr-1"}) || !slices.Equal(r.rollbacks, []string{"thr-old"}) {
			t.Fatalf("handoffs=%v rollbacks=%v", r.handoffs, r.rollbacks)
		}
		if !slices.Contains(s.unsubscribed, "thr-1") {
			t.Fatalf("fresh thread not unloaded via reserved cleanup pool: unsubscribed=%v", s.unsubscribed)
		}
	})

	t.Run("cleanup-failure-is-observable-when-cleanup-pool-full-or-unsubscribe-fails", func(t *testing.T) {
		t.Run("cleanup-pool-full", func(t *testing.T) {
			a, s := newServer(t)
			s.threadProviders = map[string]string{"thr-old": "openai"}
			r := &recorder{}
			r.onBind = func(string) {
				conn, err := a.connect(ctx(t))
				if err != nil {
					t.Errorf("connect: %v", err)
					return
				}
				conn.mu.Lock()
				for i := range maxCalls {
					conn.calls[-int64(i+1)] = make(chan message, 1)
				}
				for i := range maxCleanupCalls {
					id := -int64(maxCalls + i + 1)
					conn.calls[id] = make(chan message, 1)
					conn.cleanupCalls[id] = struct{}{}
				}
				conn.mu.Unlock()
			}
			bound := session
			bound.Native = "thr-old"
			bound.Provider = provB
			err := a.Compact(ctx(t), bound, r)
			if err == nil || !isUnsent(err) || !strings.Contains(err.Error(), "too many requests in flight") ||
				!strings.Contains(err.Error(), "unload handoff thread") || !strings.Contains(err.Error(), "too many cleanup requests in flight") {
				t.Fatalf("expected joined original + cleanup saturation error, got %v", err)
			}
			if !slices.Equal(r.rollbacks, []string{"thr-old"}) {
				t.Fatalf("rollbacks=%v", r.rollbacks)
			}
			if slices.Contains(s.unsubscribed, "thr-1") {
				t.Fatalf("unexpected unsubscribe while cleanup pool full: %v", s.unsubscribed)
			}
		})

		t.Run("unsubscribe-rpc-error", func(t *testing.T) {
			a, s := newServer(t)
			s.threadProviders = map[string]string{"thr-old": "openai"}
			s.compactError = &rpcError{Code: -32602, Message: "compact rejected"}
			s.unsubscribeError = &rpcError{Code: -32603, Message: "unsubscribe failed"}
			bound := session
			bound.Native = "thr-old"
			bound.Provider = provB
			r := &recorder{}
			err := a.Compact(ctx(t), bound, r)
			if err == nil || !isRPCRejection(err) || !strings.Contains(err.Error(), "compact rejected") ||
				!strings.Contains(err.Error(), "unload handoff thread") || !strings.Contains(err.Error(), "unsubscribe failed") {
				t.Fatalf("expected joined compact + unsubscribe error, got %v", err)
			}
			if !slices.Equal(r.rollbacks, []string{"thr-old"}) {
				t.Fatalf("rollbacks=%v", r.rollbacks)
			}
		})
	})

	t.Run("writeMu-startCtx-timeout-rolls-back-and-unloads-with-zero-wire-bytes", func(t *testing.T) {
		orig := startTimeout
		startTimeout = 100 * time.Millisecond
		t.Cleanup(func() { startTimeout = orig })

		a, s := newServer(t)
		s.threadProviders = map[string]string{"thr-old": "openai"}
		var compactWrites atomic.Int64
		wrapAgentWire(a, func(_ context.Context, msg []byte) error {
			if bytes.Contains(msg, []byte(`"thread/compact/start"`)) {
				compactWrites.Add(1)
			}
			return nil
		})
		locked := make(chan string, 1)
		r := &recorder{}
		r.onBind = func(boundID string) {
			conn, err := a.connect(ctx(t))
			if err != nil {
				t.Errorf("connect: %v", err)
				return
			}
			conn.writeMu.Lock()
			locked <- boundID
		}
		bound := session
		bound.Native = "thr-old"
		bound.Provider = provB
		errc := make(chan error, 1)
		go func() { errc <- a.Compact(ctx(t), bound, r) }()

		boundID := <-locked
		conn, err := a.connect(ctx(t))
		if err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool {
			conn.mu.Lock()
			defer conn.mu.Unlock()
			return len(conn.calls) == 1
		})
		time.Sleep(150 * time.Millisecond)
		conn.writeMu.Unlock()

		err = <-errc
		if !errors.Is(err, context.DeadlineExceeded) || !isUnsent(err) {
			t.Fatalf("expected unsent DeadlineExceeded, got %v", err)
		}
		if compactWrites.Load() != 0 {
			t.Fatalf("wrote %d thread/compact/start frames after startCtx timeout", compactWrites.Load())
		}
		if !slices.Equal(r.handoffs, []string{boundID}) || !slices.Equal(r.rollbacks, []string{"thr-old"}) {
			t.Fatalf("handoffs=%v rollbacks=%v", r.handoffs, r.rollbacks)
		}
		if !slices.Contains(s.unsubscribed, boundID) {
			t.Fatalf("fresh thread not unloaded: unsubscribed=%v", s.unsubscribed)
		}
	})

	t.Run("error-after-entering-wire-write-keeps-binding", func(t *testing.T) {
		a, s := newServer(t)
		s.threadProviders = map[string]string{"thr-old": "openai"}
		writeErr := errors.New("partial write failure")
		wrapAgentWire(a, func(_ context.Context, msg []byte) error {
			if bytes.Contains(msg, []byte(`"thread/compact/start"`)) {
				return writeErr
			}
			return nil
		})
		bound := session
		bound.Native = "thr-old"
		bound.Provider = provB
		r := &recorder{}
		err := a.Compact(ctx(t), bound, r)
		if !errors.Is(err, writeErr) || isUnsent(err) {
			t.Fatalf("expected non-unsent write error, got %v", err)
		}
		if !slices.Equal(r.handoffs, []string{"thr-1"}) || len(r.rollbacks) != 0 {
			t.Fatalf("ambiguous wire.write failure must keep binding: handoffs=%v rollbacks=%v", r.handoffs, r.rollbacks)
		}
		if slices.Contains(s.unsubscribed, "thr-1") {
			t.Fatalf("ambiguous wire.write failure must not unload thread: %v", s.unsubscribed)
		}
	})
}
