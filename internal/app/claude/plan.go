package claude

import (
	"encoding/json"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// planTool ends plan mode once the user approves the plan in its input.
const planTool = "ExitPlanMode"

// optionAllowEdits approves a plan and lets Claude Code edit files without
// asking while it carries it out.
const optionAllowEdits = "allow-edits"

// planApproval asks the user to approve the plan Claude Code wrote.
// Approving leaves plan mode for Ask, or for Accept edits.
func planApproval(req toolRequest) *apppb.Request {
	var in struct {
		Plan string `json:"plan"`
	}
	_ = json.Unmarshal(req.Input, &in)
	r := permission(req)
	p := r.GetPermission()
	p.Title = "Approve the plan"
	p.Detail = truncate(in.Plan, maxInput)
	p.Options = []*apppb.Option{
		{Id: optionAllow, Label: "Approve", Kind: apppb.OptionKind_OPTION_KIND_ALLOW_ONCE},
		{Id: optionAllowEdits, Label: "Approve and accept edits", Kind: apppb.OptionKind_OPTION_KIND_ALLOW_ONCE},
		{Id: optionDeny, Label: "Keep planning", Kind: apppb.OptionKind_OPTION_KIND_REJECT},
		stop,
	}
	return r
}

// acceptEdits is the permission update that switches the session to
// acceptEdits, as Claude Code's own plan approval does.
var acceptEdits = []any{map[string]any{"type": "setMode", "mode": "acceptEdits", "destination": "session"}}
