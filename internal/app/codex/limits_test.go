package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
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

// Turns of several plans on one app-server: an update may be any one's,
// so the sign-in's own limits are read for its turn, by limit id, and no
// other plan's turn is given anything.
func TestLimitsOfSeveralPlansReadForTheSignIn(t *testing.T) {
	window := func(used int) map[string]any {
		return map[string]any{"usedPercent": used, "windowDurationMins": 300, "resetsAt": 1800000000}
	}
	for _, tc := range []struct {
		name          string
		first, second string
		want          []string
	}{
		{name: "sign-in and provider", second: "provider-a", want: []string{"codex:primary=0.4", "codex_bengalfox:primary=0.2"}},
		{name: "two providers", first: "provider-a", second: "provider-b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, s := newServer(t)
			s.rateLimits = map[string]any{
				"rateLimits": map[string]any{"limitId": "codex", "primary": window(90)},
				"rateLimitsByLimitId": map[string]any{
					"codex_bengalfox": map[string]any{"limitName": "Spark", "primary": window(20)},
					"codex":           map[string]any{"primary": window(40)},
				},
			}
			r, err := a.connect(ctx(t))
			if err != nil {
				t.Fatal(err)
			}
			first, stopFirst := r.subscribe("first", tc.first)
			defer stopFirst()
			second, stopSecond := r.subscribe("second", tc.second)
			defer stopSecond()
			update := message{Method: "account/rateLimits/updated", Params: []byte(limitUpdate)}
			r.route(update)
			r.route(update) // while the first is read: one read answers both
			rec := &recorder{}
			if tc.want != nil {
				select {
				case m := <-first:
					if _, err := (&turn{out: rec}).handle(m); err != nil {
						t.Fatal(err)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("no read reached the sign-in's turn")
				}
			} else {
				time.Sleep(100 * time.Millisecond)
			}
			var got []string
			for _, batch := range rec.limits {
				for _, w := range batch {
					got = append(got, fmt.Sprintf("%s=%.1f", w.GetId(), w.GetUsedFraction()))
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("recorded %v, want %v", got, tc.want)
			}
			if len(first)+len(second) != 0 {
				t.Fatalf("an update reached a turn as its own: %d, %d", len(first), len(second))
			}
			s.mu.Lock()
			reads := 0
			for _, m := range s.methods {
				if m == "account/rateLimits/read" {
					reads++
				}
			}
			s.mu.Unlock()
			if reads != min(len(tc.want), 1) {
				t.Fatalf("%d reads", reads)
			}
		})
	}
}
