package fakeagent

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// PlanPrefix asks for a plan of its comma-separated steps: the fake agent
// starts the first, then finishes it and starts the next.
const PlanPrefix = "plan "

func planned(prompt string) []string {
	rest, ok := strings.CutPrefix(prompt, PlanPrefix)
	if !ok {
		return nil
	}
	var steps []string
	for s := range strings.SplitSeq(rest, ",") {
		if s = strings.TrimSpace(s); s != "" {
			steps = append(steps, s)
		}
	}
	return steps
}

// plan writes the plan of steps twice: with done steps finished, then one
// more.
func (a Agent) plan(ctx context.Context, enc *json.Encoder, steps []string, out app.Output) error {
	for done := range min(2, len(steps)) {
		if done > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(10 * a.Delay):
			}
		}
		l := line{ID: newID(), Role: "plan", Steps: steps, Done: done}
		if err := out.Live(app.Live{Item: item(l)}); err != nil {
			return err
		}
		if err := enc.Encode(l); err != nil {
			return err
		}
	}
	return nil
}

func planOf(l line) *apppb.Plan {
	p := &apppb.Plan{Whole: true}
	for i, s := range l.Steps {
		status := apppb.PlanStatus_PLAN_STATUS_PENDING
		switch {
		case i < l.Done:
			status = apppb.PlanStatus_PLAN_STATUS_COMPLETED
		case i == l.Done:
			status = apppb.PlanStatus_PLAN_STATUS_IN_PROGRESS
		}
		p.Steps = append(p.Steps, &apppb.PlanStep{Text: s, Status: status})
	}
	return p
}
