// Package agyplan reads the plan of agy's own sign-in from its documented
// script command, "agy usage --json", run at most every so often and only
// when asked.
package agyplan

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/apppb"
)

// Why a read gave nothing: each is logged once, never with agy's output.
var (
	errStatus = errors.New("agy did not report success")
	errShape  = errors.New("agy's usage is not in a known shape")
)

type usage struct {
	Status  string `json:"status"`
	Command *struct {
		Name string `json:"name"`
		Data *struct {
			Groups []struct {
				Name    string `json:"name"`
				Buckets []struct {
					ID        string   `json:"id"`
					Window    string   `json:"window"`
					Remaining *float64 `json:"remaining_fraction"`
					Reset     string   `json:"reset_time"`
				} `json:"buckets"`
			} `json:"groups"`
		} `json:"data"`
	} `json:"command"`
}

// parse reads what "agy usage --json" printed: each group's weekly and
// five-hour windows, by group. Windows of another length are left out; a
// window not as agy documents it makes the whole read nothing.
func parse(b []byte) ([]*apppb.LimitWindow, error) {
	var u usage
	if json.Unmarshal(b, &u) != nil {
		return nil, errShape
	}
	if u.Status != "SUCCESS" {
		return nil, errStatus
	}
	if u.Command == nil || u.Command.Name != "usage" || u.Command.Data == nil {
		return nil, errShape
	}
	var out []*apppb.LimitWindow
	seen := map[string]bool{}
	for _, g := range u.Command.Data.Groups {
		if g.Name == "" {
			return nil, errShape
		}
		for _, k := range g.Buckets {
			var kind apppb.LimitKind
			var label string
			switch k.Window {
			case "weekly":
				kind, label = apppb.LimitKind_LIMIT_KIND_WEEK, "Weekly"
			case "5h":
				kind, label = apppb.LimitKind_LIMIT_KIND_FIVE_HOUR, "5 hours"
			default:
				continue
			}
			if k.Remaining == nil || seen[k.ID] {
				return nil, errShape
			}
			seen[k.ID] = true
			reset, err := resetMs(k.Reset)
			if err != nil {
				return nil, errShape
			}
			used := min(1, max(0, 1-*k.Remaining))
			w := &apppb.LimitWindow{Id: k.ID, Kind: kind, Label: label, Group: g.Name,
				UsedFraction: &used, ResetsAtMs: reset, Status: status(used)}
			if !app.ValidLimitWindow(w) {
				return nil, errShape
			}
			out = append(out, w)
		}
	}
	if len(out) == 0 || len(out) > app.MaxLimitWindows {
		return nil, errShape
	}
	return out, nil
}

// resetMs is a reset time in Unix milliseconds; agy's epoch, a window not
// yet started, is none.
func resetMs(s string) (int64, error) {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return 0, err
	}
	if t.UnixMilli() <= 0 {
		return 0, nil
	}
	return t.UnixMilli(), nil
}

// status is as near its limit as a window used so much is; agy says none.
func status(used float64) apppb.LimitStatus {
	switch {
	case used >= 1:
		return apppb.LimitStatus_LIMIT_STATUS_REACHED
	case used >= .9:
		return apppb.LimitStatus_LIMIT_STATUS_WARNING
	}
	return apppb.LimitStatus_LIMIT_STATUS_OK
}
