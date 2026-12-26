package claude

import (
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// usable leaves out the windows an event reports as unread.
func usable(windows []*apppb.LimitWindow) []*apppb.LimitWindow {
	var out []*apppb.LimitWindow
	for _, w := range windows {
		if app.ValidLimitWindow(w) {
			out = append(out, w)
		}
	}
	return out
}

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
		if got := usable(parseLimits(json.RawMessage(raw))); len(got) != 0 {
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

func TestLimitsKeepCompleteWindowsAndLogOnlyShape(t *testing.T) {
	var logged strings.Builder
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&logged, nil)))
	before := limitParseFailures.Load()
	if w := parseLimits(json.RawMessage(limitEvent)); len(w) != 3 || logged.Len() != 0 {
		t.Fatalf("complete event: %v %q", w, logged.String())
	}
	// One window without its reset must not hide the others.
	w := parseLimits(json.RawMessage(`{"status":"allowed","unifiedWindows":{"five_hour":{"utilization":0.4321,"resetsAt":1800000000},"seven_day":{"utilization":0.9876},"private marker":{"resetsAt":1900000000}}}`))
	if len(w) != 3 || w[0].GetId() != "five_hour" || w[0].GetUsedFraction() != .4321 || !proto.Equal(w[1], app.UnreadLimitWindow("other")) || !proto.Equal(w[2], app.UnreadLimitWindow("seven_day")) {
		t.Fatalf("partial event: %v", w)
	}
	if w := parseLimits(json.RawMessage(`{"status":"allowed"}`)); len(w) != 0 {
		t.Fatalf("status alone reported windows: %v", w)
	}
	parseLimits(json.RawMessage(`{"status":"private marker"}`))
	line := logged.String()
	if limitParseFailures.Load() != before+2 || strings.Count(line, "\n") != 2 || strings.Count(line, "level=WARN") != 2 {
		t.Fatalf("want two warnings, got %q", line)
	}
	if !strings.Contains(line, "seven_day{utilization}") || !strings.Contains(line, "other{resetsAt}") {
		t.Fatalf("shape missing: %q", line)
	}
	for _, value := range []string{"private", "0.4321", "0.9876", "1800000000", "1900000000"} {
		if strings.Contains(line, value) {
			t.Fatalf("log holds a value %q: %q", value, line)
		}
	}
}
