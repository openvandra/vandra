package codex

import (
	"encoding/json"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// planTool is how the model keeps its plan: each call gives the whole list.
const planTool = "update_plan"

// planStep is a step of the plan as either source gives it.
type planStep struct {
	Step   string `json:"step"`
	Status string `json:"status"`
}

// The live and rollout sources spell statuses in different cases.
var planStatuses = map[string]apppb.PlanStatus{
	"pending":     apppb.PlanStatus_PLAN_STATUS_PENDING,
	"in_progress": apppb.PlanStatus_PLAN_STATUS_IN_PROGRESS,
	"inProgress":  apppb.PlanStatus_PLAN_STATUS_IN_PROGRESS,
	"completed":   apppb.PlanStatus_PLAN_STATUS_COMPLETED,
}

func planItem(id string, steps []planStep) *apppb.Item {
	p := &apppb.Plan{Whole: true}
	for _, s := range steps {
		p.Steps = append(p.Steps, &apppb.PlanStep{Text: truncate(s.Step, maxTitle), Status: planStatuses[s.Status]})
	}
	return &apppb.Item{Id: id, Kind: &apppb.Item_Plan{Plan: p}}
}

// rolloutPlan maps the model's call of the plan tool, which the rollout
// keeps only as the call itself.
func rolloutPlan(callID, arguments string) *apppb.Item {
	var args struct {
		Plan []planStep `json:"plan"`
	}
	if callID == "" || json.Unmarshal([]byte(arguments), &args) != nil {
		return nil
	}
	return planItem(planID(callID), args.Plan)
}

func planID(callID string) string { return "plan:" + callID }

// livePlanID names the plan app-server streams for a turn, which says
// nothing of the call. It is the turn's latest until the rollout's
// replaces it.
func livePlanID(turnID string) string { return "plan-live:" + turnID }
