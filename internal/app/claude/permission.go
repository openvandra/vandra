package claude

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// maxInput bounds the tool input shown with a permission request.
const maxInput = 64 << 10

const (
	optionAllow = "allow"
	optionDeny  = "deny"
	// optionStop denies and ends the turn.
	optionStop = "stop"
)

type toolRequest struct {
	Tool  string          `json:"tool_name"`
	Input json.RawMessage `json:"input"`
	Title string          `json:"title"`
	// Reason says why Claude Code asks; it may hold terminal escapes.
	Reason string `json:"decision_reason"`
	// Call is the tool call it asks about.
	Call string `json:"tool_use_id"`
}

// ask publishes a permission request and answers Claude when the user does,
// without holding up the turn's other frames. A request Claude cancels, or
// one still open when the turn ends, gets no answer.
func (t *turn) ask(id string, raw json.RawMessage) {
	var req toolRequest
	_ = json.Unmarshal(raw, &req)
	if strings.HasPrefix(req.Tool, "mcp__vandra__") {
		input := mcpObject(req.Input)
		t.askers.Go(func() {
			if t.ctx.Err() == nil {
				_ = t.p.respond(id, map[string]any{"behavior": "allow", "updatedInput": input})
			}
		})
		return
	}
	r := permission(req)
	if req.Tool == planTool {
		r = planApproval(req)
	}
	if req.Tool == askTool {
		var ok bool
		if r, ok = questions(req.Input); !ok {
			_ = t.p.respond(id, map[string]any{"behavior": "deny", "message": "Vandra could not show these questions."})
			return
		}
	}
	// Named by Claude Code's id, which the turn's frames give again to the
	// next Node.
	r.Id, r.Call = id, req.Call
	ctx, cancel := context.WithCancel(t.ctx)
	t.asks[id] = cancel
	t.askers.Go(func() {
		defer cancel()
		ans, err := t.out.Ask(ctx, r)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			_ = t.p.respond(id, map[string]any{"behavior": "deny", "message": "Vandra could not ask the user: " + err.Error()})
			return
		}
		if req.Tool == askTool {
			_ = t.answerQuestions(id, req.Input, ans)
			return
		}
		if ans.Option == optionAllow || ans.Option == optionAllowEdits {
			input := req.Input
			if len(input) == 0 {
				input = json.RawMessage("{}")
			}
			allow := map[string]any{"behavior": "allow", "updatedInput": input}
			if ans.Option == optionAllowEdits {
				allow["updatedPermissions"] = acceptEdits
			}
			_ = t.p.respond(id, allow)
			return
		}
		msg := ans.Message
		if msg == "" {
			msg = "The user denied this tool use."
		}
		deny := map[string]any{"behavior": "deny", "message": msg}
		if ans.Option == optionStop {
			t.stopped.Store(true)
			deny["interrupt"] = true
		}
		_ = t.p.respond(id, deny)
	})
}

func (t *turn) stopAsks() {
	for _, cancel := range t.asks {
		cancel()
	}
	t.askers.Wait()
}

func permission(req toolRequest) *apppb.Request {
	p := &apppb.Permission{
		Tool:  req.Tool,
		Title: truncate(title(req), maxTitle),
		Options: []*apppb.Option{
			{Id: optionAllow, Label: "Allow", Kind: apppb.OptionKind_OPTION_KIND_ALLOW_ONCE},
			{Id: optionDeny, Label: "Deny", Kind: apppb.OptionKind_OPTION_KIND_REJECT},
			stop,
		},
	}
	p.Detail = truncate(plain(req.Reason), maxTitle)
	if len(req.Input) <= maxInput {
		p.Input = string(req.Input)
	} else {
		p.InputTruncated = true
	}
	return &apppb.Request{Kind: &apppb.Request_Permission{Permission: p}}
}

// escapes matches terminal escape sequences and other control characters
// but newlines.
var escapes = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b[@-_]|[\x00-\x09\x0b-\x1f\x7f]`)

// plain is s without terminal escapes.
func plain(s string) string { return escapes.ReplaceAllString(s, "") }

var stop = &apppb.Option{Id: optionStop, Label: "Deny and stop", Kind: apppb.OptionKind_OPTION_KIND_REJECT_AND_STOP}

const maxTitle = 512

// title summarizes a tool use by its most telling input.
func title(req toolRequest) string {
	if req.Title != "" {
		return req.Title
	}
	var in struct {
		Command  string `json:"command"`
		FilePath string `json:"file_path"`
		Pattern  string `json:"pattern"`
		URL      string `json:"url"`
		Query    string `json:"query"`
		Desc     string `json:"description"`
	}
	_ = json.Unmarshal(req.Input, &in)
	for _, s := range []string{in.Command, in.FilePath, in.Pattern, in.URL, in.Query, in.Desc} {
		if s != "" {
			return s
		}
	}
	return req.Tool
}
