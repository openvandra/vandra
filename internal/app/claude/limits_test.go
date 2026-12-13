package claude

import (
	"encoding/json"
	"log/slog"
	"strconv"
	"strings"
	"testing"

	"github.com/Bowl42/vandra/internal/apppb"
)

const limitEvent = `{"status":"allowed_warning","rateLimitType":"seven_day_opus","utilization":0.93,"resetsAt":1900000000,"unifiedWindows":{"five_hour":{"utilization":0.4,"resetsAt":1800000000,"status":"allowed"},"seven_day":{"utilization":0.12,"resetsAt":1900000000}}}`

func TestLimitsEventFromFake(t *testing.T) {
	h := newHarness(t)
	if _, err := h.turn(ctx(t), "limits"); err != nil {
		t.Fatal(err)
	}
	if len(h.limits) != 1 || len(h.limits[0]) != 3 {
		t.Fatalf("limits: %v", h.limits)
	}
	w := h.limits[0]
	if w[0].GetUsedFraction() != .4 || w[0].GetResetsAtMs() != 1800000000000 || w[2].GetKind() != apppb.LimitKind_LIMIT_KIND_MODEL_WEEK || w[2].GetStatus() != apppb.LimitStatus_LIMIT_STATUS_WARNING {
		t.Fatalf("windows: %v", w)
	}
}

func TestLimitsIgnoreMalformedAndOversized(t *testing.T) {
	for _, raw := range []string{`null`, `{}`, `{"status":"other","rateLimitType":"five_hour"}`, `{"status":"allowed","rateLimitType":"five_hour","utilization":-1}`, `{"status":"allowed","rateLimitType":"five_hour","resetsAt":9223372036854775807}`, `{"status":"allowed","unifiedWindows":{"five_hour":{"utilization":0.4}}}`, strings.Repeat(" ", 16<<10) + limitEvent} {
		if got := parseLimits(json.RawMessage(raw)); len(got) != 0 {
			t.Fatalf("malformed %q: %v", raw, got)
		}
	}
	w := parseLimits(json.RawMessage(`{"status":"rejected","rateLimitType":"five_hour"}`))
	if len(w) != 1 || w[0].UsedFraction != nil || w[0].GetStatus() != apppb.LimitStatus_LIMIT_STATUS_REACHED {
		t.Fatalf("status without utilization: %v", w)
	}
	w = parseLimits(json.RawMessage(`{"status":"allowed","rateLimitType":"five_hour","utilization":1.1}`))
	if len(w) != 1 || w[0].GetUsedFraction() != 1.1 {
		t.Fatalf("over-cap usage: %v", w)
	}
}

func TestLimitParseFailureLogsOnlyCount(t *testing.T) {
	var logged strings.Builder
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug})))
	before := limitParseFailures.Load()
	parseLimits(json.RawMessage(limitEvent))
	parseLimits(json.RawMessage(`{"status":"allowed"}`))
	parseLimits(json.RawMessage(`{"status":"private marker"}`))
	line := logged.String()
	if limitParseFailures.Load() != before+1 || strings.Count(line, "\n") != 1 || !strings.Contains(line, "level=DEBUG") || !strings.Contains(line, "count="+strconv.FormatUint(before+1, 10)) || strings.Contains(line, "private") {
		t.Fatal("expected one content-free debug record for the malformed event")
	}
}
