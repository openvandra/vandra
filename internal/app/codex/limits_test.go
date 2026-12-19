package codex

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const limitUpdate = `{"rateLimits":{"limitId":"codex","primary":{"usedPercent":40,"windowDurationMins":300,"resetsAt":1800000000},"secondary":{"usedPercent":93,"windowDurationMins":10080,"resetsAt":1900000000},"credits":{"hasCredits":true,"unlimited":false,"balance":"10"},"planType":"plus"}}`

func TestLimitsNotificationRoutesWithoutThread(t *testing.T) {
	a, s := newServer(t)
	r, err := a.connect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	msgs, stop := r.subscribe("synthetic-thread", "")
	defer stop()
	s.send(map[string]any{"method": "account/rateLimits/updated", "params": json.RawMessage(limitUpdate)})
	rec := &recorder{}
	tr := &turn{out: rec}
	select {
	case m := <-msgs:
		if _, err := tr.handle(m); err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("account notification was dropped without a thread id")
	}
	if len(rec.limits) != 1 || len(rec.limits[0]) != 2 {
		t.Fatalf("limits: %v", rec.limits)
	}
	w := rec.limits[0]
	if w[0].GetKind() != apppb.LimitKind_LIMIT_KIND_FIVE_HOUR || w[0].GetUsedFraction() != .4 || w[0].GetResetsAtMs() != 1800000000000 || w[1].GetStatus() != apppb.LimitStatus_LIMIT_STATUS_WARNING {
		t.Fatalf("windows: %v", w)
	}
}

func TestLimitsIgnoreMalformedAndOversized(t *testing.T) {
	for _, raw := range []string{`null`, `{}`, `{"rateLimits":{"primary":{}}}`, `{"rateLimits":{"primary":{"usedPercent":-1}}}`, `{"rateLimits":{"primary":{"usedPercent":1,"resetsAt":9223372036854775807}}}`, `{"rateLimits":{"primary":{"usedPercent":"40"}}}`, `{"rateLimits":{"primary":{"usedPercent":1,"windowDurationMins":0}}}`, strings.Repeat(" ", 16<<10) + limitUpdate, `{"rateLimits":{"limitId":"` + strings.Repeat("x", 129) + `","primary":{"usedPercent":40}}}`} {
		if got := parseLimits(json.RawMessage(raw)); slices.ContainsFunc(got, app.ValidLimitWindow) {
			t.Fatalf("malformed %q: %v", raw, got)
		}
	}
	w := parseLimits(json.RawMessage(`{"rateLimits":{"primary":{"usedPercent":110,"windowDurationMins":null,"resetsAt":null}}}`))
	if len(w) != 1 || w[0].GetUsedFraction() != 1.1 || w[0].GetStatus() != apppb.LimitStatus_LIMIT_STATUS_REACHED {
		t.Fatalf("unknown duration and over-cap usage: %v", w)
	}
	sparse := parseLimits(json.RawMessage(`{"rateLimits":{"secondary":{"usedPercent":12,"windowDurationMins":10080}}}`))
	if len(sparse) != 1 || sparse[0].GetId() != "codex:secondary" {
		t.Fatalf("sparse: %v", sparse)
	}
}

func TestLimitsNotificationRequiresOneLiveProviderKey(t *testing.T) {
	for _, tc := range []struct {
		name, first, second string
		want                int
	}{
		{name: "different keys", second: "provider-a", want: 0},
		{name: "same home", want: 1},
		{name: "same provider", first: "provider-a", second: "provider-a", want: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _ := newServer(t)
			r, err := a.connect(ctx(t))
			if err != nil {
				t.Fatal(err)
			}
			first, stopFirst := r.subscribe("first", tc.first)
			defer stopFirst()
			second, stopSecond := r.subscribe("second", tc.second)
			defer stopSecond()
			r.route(message{Method: "turn/started", Params: []byte(`{"threadId":"first","turn":{"id":"turn-1"}}`)})
			r.route(message{Method: "turn/started", Params: []byte(`{"threadId":"second","turn":{"id":"turn-2"}}`)})
			// An idle thread status can precede completion; the turn still
			// participates in attribution for its response's limit notification.
			r.route(message{Method: "thread/status/changed", Params: []byte(`{"threadId":"second","status":{"type":"idle"}}`)})
			update := message{Method: "account/rateLimits/updated", Params: []byte(limitUpdate)}
			r.route(update)
			rec := &recorder{}
			consume := func() {
				for _, msgs := range []<-chan message{first, second} {
					for len(msgs) > 0 {
						m := <-msgs
						if m.Method == update.Method {
							if _, err := (&turn{out: rec}).handle(m); err != nil {
								t.Fatal(err)
							}
						}
					}
				}
			}
			consume()
			if len(rec.limits) != tc.want {
				t.Fatalf("recorded %d observations, want %d", len(rec.limits), tc.want)
			}
			// Completion is routed but not consumed: the next notification
			// must already see only the remaining turn's key.
			r.route(message{Method: "turn/completed", Params: []byte(`{"threadId":"second","turn":{"id":"turn-2"}}`)})
			r.route(update)
			consume()
			if len(rec.limits) != tc.want+1 {
				t.Fatalf("completion left the old key live: %v", rec.limits)
			}
		})
	}
}

func TestLimitsExplicitReachedReason(t *testing.T) {
	for _, tc := range []struct {
		reason                     string
		primary, secondary         int
		wantPrimary, wantSecondary apppb.LimitStatus
	}{
		{"rate_limit_reached", 99, 40, apppb.LimitStatus_LIMIT_STATUS_REACHED, apppb.LimitStatus_LIMIT_STATUS_OK},
		{"rate_limit_reached", 95, 100, apppb.LimitStatus_LIMIT_STATUS_OK, apppb.LimitStatus_LIMIT_STATUS_REACHED},
		{"workspace_owner_credits_depleted", 110, 93, apppb.LimitStatus_LIMIT_STATUS_UNSPECIFIED, apppb.LimitStatus_LIMIT_STATUS_UNSPECIFIED},
	} {
		raw, err := json.Marshal(map[string]any{"rateLimits": map[string]any{
			"rateLimitReachedType": tc.reason,
			"primary":              map[string]any{"usedPercent": tc.primary},
			"secondary":            map[string]any{"usedPercent": tc.secondary},
		}})
		if err != nil {
			t.Fatal(err)
		}
		w := parseLimits(raw)
		if len(w) != 2 || w[0].GetStatus() != tc.wantPrimary || w[1].GetStatus() != tc.wantSecondary {
			t.Fatalf("%s (%d/%d): %v", tc.reason, tc.primary, tc.secondary, w)
		}
	}
}

func TestLimitsKeepReadableWindowAndLogOnlyShape(t *testing.T) {
	var logged strings.Builder
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	before := limitParseFailures.Load()
	// A secondary window without its usage must not hide the primary.
	w := parseLimits(json.RawMessage(`{"rateLimits":{"limitId":"private-marker","primary":{"usedPercent":43.21,"windowDurationMins":300,"resetsAt":1800000000},"secondary":{"windowDurationMins":10080,"resetsAt":1900000000}}}`))
	if len(w) != 2 || w[0].GetId() != "private-marker:primary" || w[0].GetUsedFraction() != .4321 || !proto.Equal(w[1], app.UnreadLimitWindow("secondary")) {
		t.Fatalf("partial notification: %v", w)
	}
	line := logged.String()
	if limitParseFailures.Load() != before+1 || strings.Count(line, "level=WARN") != 1 || !strings.Contains(line, "secondary{windowDurationMins,resetsAt}") {
		t.Fatalf("want one shaped warning, got %q", line)
	}
	for _, value := range []string{"private", "43.21", "1800000000", "1900000000", "10080"} {
		if strings.Contains(line, value) {
			t.Fatalf("log holds a value %q: %q", value, line)
		}
	}
}

func planConnection() (*Agent, *pipe) {
	wire := &pipe{in: make(chan []byte), out: make(chan []byte, 8), done: make(chan struct{})}
	return &Agent{rpc: newRPC(wire)}, wire
}

func TestLimitsReadAfterHomeCompletion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		agent, wire := planConnection()
		conn := agent.rpc
		defer conn.close()
		provider, stopProvider := conn.subscribe("provider", "provider-a")
		defer stopProvider()
		_, stopHome := conn.subscribe("home", "")
		update := message{Method: "account/rateLimits/updated", Params: []byte(limitUpdate)}
		conn.route(update)
		conn.route(message{Method: "turn/completed", Params: []byte(`{"threadId":"home","turn":{"id":"first"}}`)})
		stopHome()
		if windows, err := agent.PlanLimits(t.Context(), false); err != nil || len(windows) != 0 {
			t.Fatalf("manual read without home: %v, %v", windows, err)
		}
		result := make(chan []*apppb.LimitWindow, 1)
		go func() {
			windows, err := agent.PlanLimits(t.Context(), true)
			if err != nil {
				t.Error(err)
			}
			result <- windows
		}()
		var request message
		if err := json.Unmarshal(<-wire.out, &request); err != nil || request.Method != "account/rateLimits/read" {
			t.Fatalf("read request: %v, %v", request, err)
		}
		home, stopNext := conn.subscribe("next", "")
		defer stopNext()
		conn.setActive("next", "running")
		conn.route(update)
		if windows, err := agent.PlanLimits(t.Context(), true); err != nil || len(windows) != 0 {
			t.Fatalf("concurrent read: %v, %v", windows, err)
		}
		wire.in <- []byte(`{"id":` + string(request.ID) + `,"result":{"rateLimits":{"primary":{"usedPercent":90}},"rateLimitsByLimitId":{"spark":{"primary":{"usedPercent":100}},"codex":{"primary":{"usedPercent":40}}}}}`)
		windows := <-result
		if len(windows) != 2 || windows[0].GetId() != "codex:primary" || windows[0].GetUsedFraction() != .4 || windows[1].GetId() != "spark:primary" || windows[1].GetStatus() != apppb.LimitStatus_LIMIT_STATUS_REACHED {
			t.Fatalf("plan windows: %v", windows)
		}
		<-time.After(time.Minute)
		if windows, err := agent.PlanLimits(t.Context(), true); err != nil || len(windows) != 0 || len(wire.out) != 0 {
			t.Fatalf("duplicate read: %v, %v", windows, err)
		}
		if active, _ := conn.activeTurn("next"); active != "running" || len(home)+len(provider) != 0 {
			t.Fatalf("read affected turns: active %q, queues %d and %d", active, len(home), len(provider))
		}
	})
}

func TestLimitsSkipProvidersAndClosedConnections(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		agent, wire := planConnection()
		conn := agent.rpc
		_, stopFirst := conn.subscribe("first", "provider-a")
		defer stopFirst()
		_, stopSecond := conn.subscribe("second", "provider-b")
		defer stopSecond()
		update := message{Method: "account/rateLimits/updated", Params: []byte(limitUpdate)}
		check := func() {
			t.Helper()
			synctest.Wait()
			if windows, err := agent.PlanLimits(t.Context(), true); err != nil || len(windows) != 0 || len(wire.out) != 0 {
				t.Fatalf("unexpected plan read: %v, %v", windows, err)
			}
		}
		conn.route(update)
		check()
		_, stopHome := conn.subscribe("home", "")
		defer stopHome()
		conn.route(update)
		conn.close()
		check()
	})
}

// readAfterTurn begins a read after a turn and answers the request it sends.
func readAfterTurn(t *testing.T, agent *Agent, wire *pipe, between func()) []*apppb.LimitWindow {
	t.Helper()
	done := make(chan []*apppb.LimitWindow, 1)
	go func() {
		windows, err := agent.PlanLimits(t.Context(), true)
		if err != nil {
			t.Error(err)
		}
		done <- windows
	}()
	var request message
	if err := json.Unmarshal(<-wire.out, &request); err != nil || request.Method != "account/rateLimits/read" {
		t.Fatalf("read request: %v, %v", request, err)
	}
	between()
	wire.in <- []byte(`{"id":` + string(request.ID) + `,"result":` + limitUpdate + `}`)
	return <-done
}

// TestLimitsReadAfterAnotherHomeAbandoned: a home turn ending normally
// has the sign-in's limits read after it, however another home turn on
// the connection gave up, before or after it ended, or while it read.
func TestLimitsReadAfterAnotherHomeAbandoned(t *testing.T) {
	for _, order := range []string{"abandoned first", "abandoned after", "abandoned while reading"} {
		t.Run(order, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				agent, wire := planConnection()
				conn := agent.rpc
				defer conn.close()
				_, stopProvider := conn.subscribe("provider", "provider-a")
				defer stopProvider()
				_, stopDone := conn.subscribe("done", "")
				defer stopDone()
				_, stopAbandoned := conn.subscribe("abandoned", "")
				conn.route(message{Method: "account/rateLimits/updated", Params: []byte(limitUpdate)})
				if order == "abandoned first" {
					stopAbandoned()
				}
				conn.route(message{Method: "turn/completed", Params: []byte(`{"threadId":"done","turn":{"id":"first"}}`)})
				if order == "abandoned after" {
					stopAbandoned()
				}
				windows := readAfterTurn(t, agent, wire, func() {
					if order == "abandoned while reading" {
						stopAbandoned()
					}
				})
				if len(windows) != 2 {
					t.Fatalf("read after the turn: %v", windows)
				}
			})
		})
	}
}

// TestLimitsReadAfterTurnWaitsItsTime: a read after a turn that comes
// too soon waits until it may ask, the only one to wait; closing the
// connection or the caller giving up ends the wait without asking.
func TestLimitsReadAfterTurnWaitsItsTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		agent, wire := planConnection()
		conn := agent.rpc
		_, stopProvider := conn.subscribe("provider", "provider-a")
		defer stopProvider()
		_, stopHome := conn.subscribe("home", "")
		defer stopHome()
		update := message{Method: "account/rateLimits/updated", Params: []byte(limitUpdate)}
		conn.route(update)
		if windows := readAfterTurn(t, agent, wire, func() {}); len(windows) != 2 {
			t.Fatalf("first read: %v", windows)
		}
		conn.route(update)
		late := make(chan []*apppb.LimitWindow, 1)
		go func() {
			windows, err := agent.PlanLimits(t.Context(), true)
			if err != nil {
				t.Error(err)
			}
			late <- windows
		}()
		synctest.Wait()
		for _, afterTurn := range []bool{true, false} {
			if windows, err := agent.PlanLimits(t.Context(), afterTurn); err != nil || len(windows) != 0 {
				t.Fatalf("second read, after a turn %v: %v, %v", afterTurn, windows, err)
			}
		}
		time.Sleep(planReadGap - time.Second)
		synctest.Wait()
		if len(wire.out) != 0 || len(late) != 0 {
			t.Fatal("read before its time")
		}
		time.Sleep(time.Second)
		var request message
		if err := json.Unmarshal(<-wire.out, &request); err != nil || request.Method != "account/rateLimits/read" {
			t.Fatalf("late request: %v, %v", request, err)
		}
		wire.in <- []byte(`{"id":` + string(request.ID) + `,"result":` + limitUpdate + `}`)
		if windows := <-late; len(windows) != 2 {
			t.Fatalf("late read: %v", windows)
		}

		conn.route(update)
		ctx, cancel := context.WithCancel(t.Context())
		gaveUp := make(chan []*apppb.LimitWindow, 1)
		go func() {
			windows, _ := agent.PlanLimits(ctx, true)
			gaveUp <- windows
		}()
		synctest.Wait()
		cancel()
		if windows := <-gaveUp; len(windows) != 0 {
			t.Fatalf("read of a caller gone: %v", windows)
		}
		closed := make(chan []*apppb.LimitWindow, 1)
		go func() {
			windows, _ := agent.PlanLimits(t.Context(), true)
			closed <- windows
		}()
		synctest.Wait()
		conn.close()
		if windows := <-closed; len(windows) != 0 {
			t.Fatalf("read of a closed connection: %v", windows)
		}
		time.Sleep(time.Hour)
		if len(wire.out) != 0 {
			t.Fatal("request after the wait ended")
		}
	})
}

func TestLimitsReadBacksOffWithoutLoggingServerText(t *testing.T) {
	var logged strings.Builder
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	synctest.Test(t, func(t *testing.T) {
		agent, server := newServer(t)
		conn, err := agent.connect(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		_, stopProvider := conn.subscribe("provider", "provider-a")
		defer stopProvider()
		_, stopHome := conn.subscribe("home", "")
		defer stopHome()
		update := message{Method: "account/rateLimits/updated", Params: []byte(limitUpdate)}
		reads := func() int {
			synctest.Wait()
			server.mu.Lock()
			defer server.mu.Unlock()
			return strings.Count(strings.Join(server.methods, " "), "account/rateLimits/read")
		}
		read := func() ([]*apppb.LimitWindow, error) { return agent.PlanLimits(t.Context(), false) }
		conn.route(update)
		if _, err := read(); err == nil || reads() != 1 {
			t.Fatalf("first read: %v, %d reads", err, reads())
		}
		for i, wait := range []time.Duration{time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 16 * time.Minute, 32 * time.Minute, time.Hour, time.Hour} {
			time.Sleep(wait - time.Second)
			if _, err := read(); err != nil || reads() != i+1 {
				t.Fatalf("read %d before its backoff of %v: %v, %d reads", i+2, wait, err, reads())
			}
			time.Sleep(time.Second)
			if _, err := read(); err == nil || reads() != i+2 {
				t.Fatalf("read %d after its backoff of %v: %v, %d reads", i+2, wait, err, reads())
			}
		}
		line := logged.String()
		if !strings.Contains(line, "reason=rpc_-32600 count=9") || strings.Contains(line, "SECRET-MARKER-123") {
			t.Fatalf("failure log: %q", line)
		}
		server.mu.Lock()
		server.rateLimits = json.RawMessage(limitUpdate)
		server.mu.Unlock()
		time.Sleep(time.Hour)
		if windows, err := read(); err != nil || len(windows) != 2 || reads() != 10 {
			t.Fatalf("read after failures: %v, %v", windows, err)
		}
		conn.route(update)
		time.Sleep(planReadGap - time.Second)
		if windows, err := read(); err != nil || len(windows) != 0 || reads() != 10 {
			t.Fatalf("read within the gap: %v, %v", windows, err)
		}
		time.Sleep(time.Second)
		if windows, err := read(); err != nil || len(windows) != 2 || reads() != 11 {
			t.Fatalf("read after the gap: %v, %v", windows, err)
		}
		time.Sleep(time.Hour)
		if windows, err := read(); err != nil || len(windows) != 0 || reads() != 11 {
			t.Fatalf("read with none due: %v, %v", windows, err)
		}
	})
}
