package claude

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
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

// parseLimits keeps the usable windows of a rate_limit_event. A window
// missing its usage or reset is dropped alone; the others still count.
// What was dropped is reported as unread windows, so the Node can tell it
// from an event of status alone. Failures are logged by the shape of the
// event, never by its values.
func parseLimits(raw json.RawMessage) []*apppb.LimitWindow {
	windows, dropped, ok := decodeLimits(raw)
	if !ok || len(dropped) > 0 {
		slog.Warn("Claude rate_limit_event incomplete", "count", limitParseFailures.Add(1), "kept", len(windows), "dropped", dropped, "shape", limitShape(raw))
	}
	if !ok {
		return []*apppb.LimitWindow{app.UnreadLimitWindow("event")}
	}
	for _, name := range dropped {
		windows = append(windows, app.UnreadLimitWindow(name))
	}
	return windows
}

// A valid status alone reports no windows. ok is false for an event that
// could not be read at all; dropped names the windows left out of one that
// could.
func decodeLimits(raw json.RawMessage) (out []*apppb.LimitWindow, dropped []string, ok bool) {
	if len(raw) > 16<<10 {
		return nil, nil, false
	}
	var n limitInfo
	if json.Unmarshal(raw, &n) != nil || n.Status == "" || len(n.Windows) > app.MaxLimitWindows {
		return nil, nil, false
	}
	if _, ok := limitStatus(n.Status); !ok {
		return nil, nil, false
	}
	out = make([]*apppb.LimitWindow, 0, len(n.Windows)+1)
	// Stable order makes a multi-window observation deterministic.
	for _, id := range slices.Sorted(maps.Keys(n.Windows)) {
		v := n.Windows[id]
		var w *apppb.LimitWindow
		if v.Used != nil && v.Reset != nil {
			w = claudeWindow(id, v.Used, *v.Reset, v.Status)
		}
		if w == nil {
			dropped = append(dropped, windowName(id))
			continue
		}
		out = append(out, w)
	}
	if n.Type != "" {
		if _, ok := n.Windows[n.Type]; !ok {
			if w := claudeWindow(n.Type, n.Used, n.Reset, n.Status); w != nil {
				out = append(out, w)
			} else {
				dropped = append(dropped, windowName(n.Type))
			}
		}
	}
	if len(out) > app.MaxLimitWindows {
		dropped = append(dropped, windowName(out[len(out)-1].GetId()))
		out = out[:app.MaxLimitWindows]
	}
	return out, dropped, true
}

// windowName names a window in a log: its own name if Vandra knows it.
func windowName(id string) string {
	switch id {
	case "five_hour", "seven_day", "seven_day_opus", "seven_day_sonnet", "seven_day_overage_included":
		return id
	}
	return "other"
}

// limitShape describes which known fields an event and each of its
// windows carry, for a log that must not hold their values.
func limitShape(raw json.RawMessage) string {
	if len(raw) > 16<<10 {
		return "oversized"
	}
	var top map[string]json.RawMessage
	if json.Unmarshal(raw, &top) != nil {
		return "unreadable"
	}
	shape := fields(top, "status", "rateLimitType", "utilization", "resetsAt", "unifiedWindows")
	var windows map[string]map[string]json.RawMessage
	if json.Unmarshal(top["unifiedWindows"], &windows) != nil {
		return shape
	}
	for i, id := range slices.Sorted(maps.Keys(windows)) {
		if i == app.MaxLimitWindows {
			shape += fmt.Sprintf(" +%d", len(windows)-i)
			break
		}
		shape += " " + windowName(id) + "{" + fields(windows[id], "utilization", "resetsAt", "status") + "}"
	}
	return shape
}

// fields lists which of known are set, and how many other keys there are.
func fields(m map[string]json.RawMessage, known ...string) string {
	var have []string
	extra := len(m)
	for _, k := range known {
		if v, ok := m[k]; ok {
			extra--
			if string(v) != "null" {
				have = append(have, k)
			}
		}
	}
	if extra > 0 {
		have = append(have, fmt.Sprintf("+%d", extra))
	}
	return strings.Join(have, ",")
}
