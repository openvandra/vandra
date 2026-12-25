package app

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/openvandra/vandra/internal/app/internal/refs"
	"github.com/openvandra/vandra/internal/apppb"
)

const maxReadChars = 2000

func readTurn(it *apppb.Item) (*apppb.ReadTurn, bool) {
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
		role, limit = "tool_call", 300
		detail := k.ToolCall.GetTitle()
		if detail == "" {
			detail = k.ToolCall.GetInput()
		}
		text = strings.Join(strings.Fields(k.ToolCall.GetTool()+" "+detail), " ")
		truncated = k.ToolCall.GetInputTruncated()
	case *apppb.Item_ToolResult:
		role, text = "tool_result", k.ToolResult.GetOutput()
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
