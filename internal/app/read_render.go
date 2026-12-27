package app

import (
	"context"
	"fmt"
	"google.golang.org/protobuf/proto"
	"strings"
	"unicode/utf8"

	"github.com/openvandra/vandra/internal/app/internal/refs"
	"github.com/openvandra/vandra/internal/apppb"
)

const maxReadChars = 2000

type uiCalls map[string]bool

func (calls uiCalls) note(call *apppb.ToolCall) {
	if calls != nil && call.GetCallId() != "" {
		calls[call.GetCallId()] = isUIToolCall(call)
	}
}

// A page can begin between a tool call and its result. Only look back for
// a candidate card, and never carry identifiers across transcript epochs.
func (a *App) priorUICalls(ctx context.Context, log string, epoch [16]byte, start, before uint64, calls uiCalls, it *apppb.Item) {
	result := it.GetToolResult()
	if result == nil || result.CallId == "" || result.Error || result.Running || !strings.Contains(result.Output, `"a2ui"`) {
		return
	}
	if _, known := calls[result.CallId]; known {
		return
	}
	from := max(start, before-min(before, uint64(maxReadLimit)))
	prior := uiCalls{}
	for from < before {
		page, err := a.transcripts.readLog(ctx, log, from, int(before-from), 256<<10)
		if err != nil || page.Epoch != epoch || len(page.Entries) == 0 {
			return
		}
		for _, b := range page.Entries {
			var row apppb.Item
			if proto.Unmarshal(b, &row) == nil {
				prior.note(row.GetToolCall())
			}
			from++
		}
	}
	for id, ok := range prior {
		if _, seen := calls[id]; !seen {
			calls[id] = ok
		}
	}
	calls[result.CallId] = prior[result.CallId]
}

func readTurn(it *apppb.Item) (*apppb.ReadTurn, bool) { return uiCalls(nil).render(it) }
func (calls uiCalls) render(it *apppb.Item) (*apppb.ReadTurn, bool) {
	var role, text string
	limit, truncated := maxReadChars, false
	switch k := it.GetKind().(type) {
	case *apppb.Item_User:
		role, text = "user", k.User.GetText()
		if n := len(k.User.GetImages()); n > 0 {
			text += fmt.Sprintf(" [%d images]", n)
		}
	case *apppb.Item_Agent:
		role, text = "assistant", k.Agent.GetText()
	case *apppb.Item_Reasoning:
		text = strings.TrimSpace(k.Reasoning.GetText())
		if text == "" {
			return nil, false
		}
		role = "reasoning"
	case *apppb.Item_ToolCall:
		calls.note(k.ToolCall)
		role, limit = "tool_call", 300
		if isUIToolCall(k.ToolCall) {
			text = "ui_show"
			break
		}
		detail := k.ToolCall.GetTitle()
		if detail == "" {
			detail = k.ToolCall.GetInput()
		}
		text = strings.Join(strings.Fields(k.ToolCall.GetTool()+" "+detail), " ")
		truncated = k.ToolCall.GetInputTruncated()
	case *apppb.Item_ToolResult:
		role, text = "tool_result", k.ToolResult.GetOutput()
		if calls[k.ToolResult.GetCallId()] && !k.ToolResult.GetRunning() && !k.ToolResult.GetError() {
			if summary, ok := uiToolSummary(text); ok {
				text, limit = summary, maxReadBytes
				break
			}
		}
		if k.ToolResult.GetError() {
			role = "tool_error"
		}
		if k.ToolResult.GetRunning() {
			// What a running tool printed so far: its latest is what tells.
			role = "tool_output"
			if n := len(text); n > maxReadChars {
				text = "…" + lastBytes(text, maxReadChars)
			}
		}
		truncated = k.ToolResult.GetOutputTruncated()
	case *apppb.Item_Notice:
		role, text = "notice", k.Notice.GetText()
	case *apppb.Item_Task:
		role, text = "task", strings.TrimSpace(k.Task.GetSummary()+"\n"+k.Task.GetEvent()+"\n"+k.Task.GetResult())
	case *apppb.Item_Compaction:
		role, text = "compaction", k.Compaction.GetSummary()
		if text == "" {
			text = "conversation compacted"
		}
	case *apppb.Item_Interruption:
		role, text = "interruption", "stopped by the user"
	case *apppb.Item_Retry:
		r := k.Retry
		role, text = "retry", fmt.Sprintf("attempt %d", r.GetAttempt())
		if r.GetMax() > 0 {
			text += fmt.Sprintf(" of %d", r.GetMax())
		}
		if r.GetError() != "" {
			text += ": " + r.GetError()
		}
	default:
		return nil, false
	}
	if n := utf8.RuneCountInString(text); n > limit {
		end, count := 0, 0
		for i := range text {
			if count == limit {
				end = i
				break
			}
			count++
		}
		end = refStart(text, end)
		text = text[:end] + fmt.Sprintf(" … [cut, %d more characters]", n-utf8.RuneCountInString(text[:end]))
	} else if truncated {
		text += " … [cut]"
	}
	return &apppb.ReadTurn{Role: role, Text: text}, true
}

// refStart moves a cut at end back to the start of the reference it would
// split: an agent reading it needs a reference whole.
func refStart(text string, end int) int {
	at := 0
	for _, p := range refs.Parse(text[:min(len(text), end+refs.MaxTag)]) {
		if p.Tag != nil && at < end && end < at+len(p.Source) {
			return at
		}
		at += len(p.Source)
		if at >= end {
			break
		}
	}
	return end
}
