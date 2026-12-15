package codex

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync/atomic"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/apppb"
)

type rateLimitWindow struct {
	Used    *float64 `json:"usedPercent"`
	Minutes *int64   `json:"windowDurationMins"`
	Reset   int64    `json:"resetsAt"`
}

type rateLimitSnapshot struct {
	Reached   *string          `json:"rateLimitReachedType"`
	ID        string           `json:"limitId"`
	Name      string           `json:"limitName"`
	Primary   *rateLimitWindow `json:"primary"`
	Secondary *rateLimitWindow `json:"secondary"`
}

// codexWindows keeps the usable windows of n; dropped names the others.
func codexWindows(n rateLimitSnapshot) (out []*apppb.LimitWindow, dropped []string) {
	id := n.ID
	if id == "" {
		id = "codex"
	}
	atLimit := false
	for _, v := range []*rateLimitWindow{n.Primary, n.Secondary} {
		if v != nil && v.Used != nil && *v.Used >= 100 {
			atLimit = true
		}
	}
	for i, v := range []*rateLimitWindow{n.Primary, n.Secondary} {
		if v == nil {
			continue
		}
		suffix := []string{"primary", "secondary"}[i]
		if v.Used == nil || v.Reset < 0 || v.Reset > math.MaxInt64/1000 || v.Minutes != nil && *v.Minutes <= 0 {
			dropped = append(dropped, suffix)
			continue
		}
		kind, label := apppb.LimitKind_LIMIT_KIND_OTHER, suffix
		if v.Minutes != nil {
			label = fmt.Sprintf("%d minutes", *v.Minutes)
			switch *v.Minutes {
			case 300:
				kind, label = apppb.LimitKind_LIMIT_KIND_FIVE_HOUR, "5 hours"
			case 10080:
				kind, label = apppb.LimitKind_LIMIT_KIND_WEEK, "Weekly"
				if id != "codex" {
					kind = apppb.LimitKind_LIMIT_KIND_MODEL_WEEK
				}
			}
		}
		if n.Name != "" {
			label = n.Name + " · " + label
		} else if id != "codex" {
			label = id + " · " + label
		}
		used := *v.Used / 100
		status := apppb.LimitStatus_LIMIT_STATUS_OK
		switch {
		case n.Reached == nil:
			if used >= 1 {
				status = apppb.LimitStatus_LIMIT_STATUS_REACHED
			} else if used >= .9 {
				status = apppb.LimitStatus_LIMIT_STATUS_WARNING
			}
		case *n.Reached == "rate_limit_reached":
			if used >= 1 || i == 0 && !atLimit {
				status = apppb.LimitStatus_LIMIT_STATUS_REACHED
			}
		default:
			// Spend-control exhaustion does not identify an exhausted plan window.
			status = apppb.LimitStatus_LIMIT_STATUS_UNSPECIFIED
		}
		w := &apppb.LimitWindow{Id: id + ":" + suffix, Kind: kind, Label: label, UsedFraction: &used, ResetsAtMs: v.Reset * 1000, Status: status}
		if !app.ValidLimitWindow(w) {
			dropped = append(dropped, suffix)
			continue
		}
		out = append(out, w)
	}
	return out, dropped
}

var limitParseFailures atomic.Uint64

// parseLimits accepts an account/rateLimits/updated notification. A window
// that cannot be read is dropped alone; failures are logged by the shape
// of the notification, never by its values.
func parseLimits(raw json.RawMessage) []*apppb.LimitWindow {
	var p struct {
		Limits rateLimitSnapshot `json:"rateLimits"`
	}
	if len(raw) > 16<<10 || json.Unmarshal(raw, &p) != nil {
		slog.Warn("Codex rateLimits notification unreadable", "count", limitParseFailures.Add(1), "shape", limitShape(raw))
		return []*apppb.LimitWindow{app.UnreadLimitWindow("event")}
	}
	windows, dropped := codexWindows(p.Limits)
	if len(dropped) > 0 {
		slog.Warn("Codex rateLimits notification incomplete", "count", limitParseFailures.Add(1), "kept", len(windows), "dropped", dropped, "shape", limitShape(raw))
	}
	// What was dropped is reported as unread windows, so the Node can tell
	// it from a notification without windows.
	for _, name := range dropped {
		windows = append(windows, app.UnreadLimitWindow(name))
	}
	return windows
}

// limitShape describes which known fields a notification's windows carry,
// for a log that must not hold their values.
func limitShape(raw json.RawMessage) string {
	if len(raw) > 16<<10 {
		return "oversized"
	}
	var p struct {
		Limits map[string]json.RawMessage `json:"rateLimits"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return "unreadable"
	}
	if p.Limits == nil {
		return "no rateLimits"
	}
	shape := fields(p.Limits, "limitId", "limitName", "rateLimitReachedType", "primary", "secondary")
	for _, name := range []string{"primary", "secondary"} {
		var w map[string]json.RawMessage
		if json.Unmarshal(p.Limits[name], &w) == nil && w != nil {
			shape += " " + name + "{" + fields(w, "usedPercent", "windowDurationMins", "resetsAt") + "}"
		}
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
