// Package agyplan reads the plan of agy's own sign-in from its documented
// script command, "agy usage --json", run at most every so often and only
// when asked.
package agyplan

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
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
// five-hour windows, by group. Windows of another length are left out, as
// is a window or group not as agy documents it, the others kept; whole
// groups are kept, the first, while they fit in what a plan may hold.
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
			continue
		}
		var group []*apppb.LimitWindow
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
			reset, err := resetMs(k.Reset)
			if k.Remaining == nil || seen[k.ID] || err != nil {
				continue
			}
			used := max(0, 1-*k.Remaining)
			w := &apppb.LimitWindow{Id: k.ID, Kind: kind, Label: label, Group: g.Name,
				UsedFraction: &used, ResetsAtMs: reset, Status: status(used)}
			if !app.ValidLimitWindow(w) {
				continue
			}
			seen[k.ID] = true
			group = append(group, w)
		}
		if len(out)+len(group) > app.MaxLimitWindows {
			break
		}
		out = append(out, group...)
	}
	if len(out) == 0 {
		return nil, errShape
	}
	return out, nil
}

// resetMs is a reset time in Unix milliseconds; empty or agy's epoch, a
// window not yet started, is none.
func resetMs(s string) (int64, error) {
	if s == "" {
		return 0, nil
	}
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
