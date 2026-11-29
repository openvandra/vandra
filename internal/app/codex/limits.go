package codex

import (
	"encoding/json"
	"fmt"
	"math"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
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

func codexWindows(n rateLimitSnapshot) ([]*apppb.LimitWindow, bool) {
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
	var out []*apppb.LimitWindow
	for i, v := range []*rateLimitWindow{n.Primary, n.Secondary} {
		if v == nil {
			continue
		}
		if v.Used == nil || v.Reset < 0 || v.Reset > math.MaxInt64/1000 || v.Minutes != nil && *v.Minutes <= 0 {
			return nil, false
		}
		suffix := []string{"primary", "secondary"}[i]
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
			return nil, false
		}
		out = append(out, w)
	}
	return out, true
}

// parseLimits accepts an account/rateLimits/updated notification.
func parseLimits(raw json.RawMessage) []*apppb.LimitWindow {
	if len(raw) > 16<<10 {
		return nil
	}
	var p struct {
		Limits rateLimitSnapshot `json:"rateLimits"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return nil
	}
	windows, _ := codexWindows(p.Limits)
	return windows
}
