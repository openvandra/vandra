package codex

import (
	"context"
	"encoding/json"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

// maxInput bounds the input shown with an approval request.
const maxInput = 64 << 10

const (
	optionAllow = "allow"
	optionDeny  = "deny"
	// optionStop denies and ends the turn.
	optionStop = "stop"
)

type approvalParams struct {
	// ThreadID is a subagent's, when it asks.
	ThreadID string `json:"threadId"`
	TurnID   string `json:"turnId"`
	ItemID   string `json:"itemId"`
	Reason   string `json:"reason"`
	Command  string `json:"command"`
	Cwd      string `json:"cwd"`
	Actions  []struct {
		Command string `json:"command"`
	} `json:"commandActions"`
	// Set when a file change asks for lasting write access to a root.
	GrantRoot           *string         `json:"grantRoot"`
	NetworkContext      json.RawMessage `json:"networkApprovalContext"`
	AdditionalPermitted json.RawMessage `json:"additionalPermissions"`
}

// request answers a request from Codex. Command and file change approvals
// go to the user, one use at a time, and so do questions; anything else,
// and any approval that would grant more than that one use, is declined,
// so consent is never implied.
//
// A subagent's requests come to the turn that started it, and are asked of
// the user the same way.
func (t *turn) request(m message) {
	var p approvalParams
	_ = json.Unmarshal(m.Params, &p)
	// The turn asking: this one, or a subagent's.
	thread, turn := t.thread, t.id
	if p.ThreadID != "" && p.ThreadID != t.thread {
		thread, turn = p.ThreadID, p.TurnID
	}
	var req *apppb.Request
	switch m.Method {
	case "item/tool/call":
		t.callTool(m)
		return
	case "item/commandExecution/requestApproval":
		if p.TurnID == turn && isNull(p.NetworkContext) && isNull(p.AdditionalPermitted) {
			title := p.Command
			if len(p.Actions) > 0 && p.Actions[0].Command != "" {
				title = p.Actions[0].Command
			}
			input, _ := json.Marshal(map[string]string{"command": p.Command, "cwd": p.Cwd, "reason": p.Reason})
			req = permission(shellTool, title, p.Reason, input)
		}
	case "item/fileChange/requestApproval":
		if p.TurnID == turn && p.GrantRoot == nil {
			title := p.Reason
			if title == "" {
				title = "Change files"
			}
			input, _ := json.Marshal(map[string]any{"changes": t.changes[p.ItemID], "reason": p.Reason})
			req = permission("apply_patch", title, "", input)
		}
	case "item/tool/requestUserInput":
		var ok bool
		if req, ok = questions(m.Params, turn); !ok {
			_ = t.r.respond(m.ID, inputAnswers(app.Answer{}))
			return
		}
	default:
		_ = t.r.respondError(m.ID, "Vandra does not handle "+m.Method)
		return
	}
	if req == nil {
		_ = t.r.respond(m.ID, map[string]any{"decision": "decline"})
		return
	}
	req.Call = p.ItemID
	ctx, cancel := context.WithCancel(t.ctx)
	t.asks[string(m.ID)] = cancel
	t.askers.Go(func() {
		defer cancel()
		ans, err := t.out.Ask(ctx, req)
		if ctx.Err() != nil {
			return // withdrawn by Codex, or the turn ended
		}
		if req.GetQuestions() != nil {
			if err != nil {
				ans = app.Answer{}
			}
			_ = t.r.respond(m.ID, inputAnswers(ans))
			return
		}
		decision := "decline"
		switch {
		case err != nil:
		case ans.Option == optionAllow:
			decision = "accept"
		case ans.Option == optionStop:
			t.stopped.Store(true)
			decision = "cancel" // declines and interrupts the turn
			if thread != t.thread && !t.noInterrupt {
				// The subagent's turn stops; so does the one it serves.
				interrupt(t.r, t.thread, t.id)
			}
		}
		if decision == "decline" && ans.Message != "" {
			t.steer(ctx, thread, turn, ans.Message)
		}
		_ = t.r.respond(m.ID, map[string]any{"decision": decision})
	})
}

// steer gives the turn a message from the user. Codex takes no message
// with a refusal, so a denial's comes this way, while Codex still waits
// for the refusal: the model then gets both together.
func (t *turn) steer(ctx context.Context, thread, turn, msg string) {
	_ = t.r.call(ctx, "turn/steer", map[string]any{
		"threadId":       thread,
		"input":          []any{map[string]any{"type": "text", "text": msg, "text_elements": []any{}}},
		"expectedTurnId": turn,
	}, nil)
}

func (t *turn) stopAsks() {
	t.stopCalls()
	for _, cancel := range t.asks {
		cancel()
	}
	t.askers.Wait()
}

func isNull(raw json.RawMessage) bool { return len(raw) == 0 || string(raw) == "null" }

// permission asks to use tool; detail is why Codex asks.
func permission(tool, title, detail string, input []byte) *apppb.Request {
	p := &apppb.Permission{
		Tool:   tool,
		Title:  truncate(title, maxTitle),
		Detail: truncate(detail, maxTitle),
		Options: []*apppb.Option{
			{Id: optionAllow, Label: "Allow", Kind: apppb.OptionKind_OPTION_KIND_ALLOW_ONCE},
			{Id: optionDeny, Label: "Deny", Kind: apppb.OptionKind_OPTION_KIND_REJECT},
			{Id: optionStop, Label: "Deny and stop", Kind: apppb.OptionKind_OPTION_KIND_REJECT_AND_STOP},
		},
	}
	if len(input) <= maxInput {
		p.Input = string(input)
	} else {
		p.InputTruncated = true
	}
	return &apppb.Request{Kind: &apppb.Request_Permission{Permission: p}}
}
