package claude

import (
	"encoding/json"
	"regexp"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// Claude Code keeps its plan with one of two sets of tools: TodoWrite
// writes the whole list each time; TaskCreate adds a task, numbered in its
// result, and TaskUpdate changes one by its number. Their calls and
// results map to plan items rather than to tool calls.
const (
	todoWrite  = "TodoWrite"
	taskCreate = "TaskCreate"
	taskUpdate = "TaskUpdate"
)

var planStatuses = map[string]apppb.PlanStatus{
	"pending":     apppb.PlanStatus_PLAN_STATUS_PENDING,
	"in_progress": apppb.PlanStatus_PLAN_STATUS_IN_PROGRESS,
	"completed":   apppb.PlanStatus_PLAN_STATUS_COMPLETED,
	"deleted":     apppb.PlanStatus_PLAN_STATUS_DELETED,
}

// planCall maps a call of a plan tool to a plan item, or to none for
// TaskCreate, whose result says the task's number. ok is false for any
// other tool.
func planCall(id string, b block) (it *apppb.Item, ok bool) {
	switch b.Name {
	case todoWrite:
		var in struct {
			Todos []struct {
				Content string `json:"content"`
				Status  string `json:"status"`
			} `json:"todos"`
		}
		if json.Unmarshal(b.Input, &in) != nil {
			return nil, false
		}
		p := &apppb.Plan{Whole: true}
		for _, t := range in.Todos {
			p.Steps = append(p.Steps, &apppb.PlanStep{Text: truncate(t.Content, maxTitle), Status: planStatuses[t.Status]})
		}
		return planItem(id, p), true
	case taskCreate:
		return nil, true
	case taskUpdate:
		var in struct {
			ID      string `json:"taskId"`
			Subject string `json:"subject"`
			Status  string `json:"status"`
		}
		if json.Unmarshal(b.Input, &in) != nil || in.ID == "" {
			return nil, false
		}
		step := &apppb.PlanStep{Id: in.ID, Text: truncate(in.Subject, maxTitle), Status: planStatuses[in.Status]}
		return planItem(id, &apppb.Plan{Steps: []*apppb.PlanStep{step}}), true
	}
	return nil, false
}

// created matches what TaskCreate returns.
var created = regexp.MustCompile(`^Task #(\d+) created successfully: (.+)$`)

// taskCreated maps TaskCreate's result to the task it added, or returns
// nil for any other result.
func taskCreated(id, out string) *apppb.Item {
	m := created.FindStringSubmatch(out)
	if m == nil {
		return nil
	}
	step := &apppb.PlanStep{Id: m[1], Text: truncate(m[2], maxTitle), Status: apppb.PlanStatus_PLAN_STATUS_PENDING}
	return planItem(id, &apppb.Plan{Steps: []*apppb.PlanStep{step}})
}

func planItem(id string, p *apppb.Plan) *apppb.Item {
	return &apppb.Item{Id: id, Kind: &apppb.Item_Plan{Plan: p}}
}
