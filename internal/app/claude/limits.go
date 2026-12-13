package claude

import (
	"encoding/json"
	"log/slog"
	"maps"
	"math"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/apppb"
)

type limitInfo struct {
	Status  string   `json:"status"`
	Type    string   `json:"rateLimitType"`
	Used    *float64 `json:"utilization"`
	Reset   int64    `json:"resetsAt"`
	Windows map[string]struct {
		Used   *float64 `json:"utilization"`
		Reset  *int64   `json:"resetsAt"`
		Status string   `json:"status"`
	} `json:"unifiedWindows"`
}

func limitStatus(s string) (apppb.LimitStatus, bool) {
	switch s {
	case "allowed":
		return apppb.LimitStatus_LIMIT_STATUS_OK, true
	case "allowed_warning":
		return apppb.LimitStatus_LIMIT_STATUS_WARNING, true
	case "rejected":
		return apppb.LimitStatus_LIMIT_STATUS_REACHED, true
	case "":
		return apppb.LimitStatus_LIMIT_STATUS_UNSPECIFIED, true
	}
	return 0, false
}

func claudeWindow(id string, used *float64, reset int64, status string) *apppb.LimitWindow {
	st, ok := limitStatus(status)
	if !ok || reset < 0 || reset > math.MaxInt64/1000 {
		return nil
	}
	kind, label := apppb.LimitKind_LIMIT_KIND_OTHER, strings.ReplaceAll(id, "_", " ")
	switch id {
	case "five_hour":
		kind, label = apppb.LimitKind_LIMIT_KIND_FIVE_HOUR, "5 hours"
	case "seven_day":
		kind, label = apppb.LimitKind_LIMIT_KIND_WEEK, "Weekly"
	case "seven_day_opus":
		kind, label = apppb.LimitKind_LIMIT_KIND_MODEL_WEEK, "Weekly · Opus"
	case "seven_day_sonnet":
		kind, label = apppb.LimitKind_LIMIT_KIND_MODEL_WEEK, "Weekly · Sonnet"
	case "seven_day_overage_included":
		kind, label = apppb.LimitKind_LIMIT_KIND_MODEL_WEEK, "Weekly · included overage"
	}
	w := &apppb.LimitWindow{Id: id, Kind: kind, Label: label, UsedFraction: used, ResetsAtMs: reset * 1000, Status: st}
	if !app.ValidLimitWindow(w) {
		return nil
	}
	return w
}

var limitParseFailures atomic.Uint64

func parseLimits(raw json.RawMessage) []*apppb.LimitWindow {
	windows := decodeLimits(raw)
	if windows == nil {
		slog.Debug("Claude rate_limit_event parse failed", "count", limitParseFailures.Add(1))
	}
	return windows
}

// A valid status alone reports no windows. Reserve nil for malformed events.
func decodeLimits(raw json.RawMessage) []*apppb.LimitWindow {
	if len(raw) > 16<<10 {
		return nil
	}
	var n limitInfo
	if json.Unmarshal(raw, &n) != nil || n.Status == "" || len(n.Windows) > app.MaxLimitWindows {
		return nil
	}
	if _, ok := limitStatus(n.Status); !ok {
		return nil
	}
	out := make([]*apppb.LimitWindow, 0, len(n.Windows))
	// Stable order makes a multi-window observation deterministic.
	for _, id := range slices.Sorted(maps.Keys(n.Windows)) {
		v := n.Windows[id]
		if v.Used == nil || v.Reset == nil {
			return nil
		}
		w := claudeWindow(id, v.Used, *v.Reset, v.Status)
		if w == nil {
			return nil
		}
		out = append(out, w)
	}
	if n.Type != "" {
		if _, ok := n.Windows[n.Type]; !ok {
			w := claudeWindow(n.Type, n.Used, n.Reset, n.Status)
			if w == nil {
				return nil
			}
			out = append(out, w)
		}
	}
	if len(out) > app.MaxLimitWindows {
		return nil
	}
	return out
}
