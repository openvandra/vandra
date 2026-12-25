package fakeagent

import (
	"bufio"
	"context"
	"encoding/json"
	"os"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

// Subagent makes up what the subagent call handed its task to did: it was
// asked the task, ran a pretend command, and reported; or, as its line
// says, called a Node tool.
func (a Agent) Subagent(_ context.Context, s app.SessionRef, call string) ([]*apppb.Item, bool, error) {
	f, err := os.Open(a.TranscriptPath(s))
	if err != nil {
		return nil, false, nil
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 16<<20)
	for sc.Scan() {
		var l line
		if json.Unmarshal(sc.Bytes(), &l) != nil || l.Role != "tool" || !l.Delegate || l.CallID != call {
			continue
		}
		id := func(s string) string { return call + "/" + s }
		if l.NodeTool != "" {
			return []*apppb.Item{{Id: id("node"), Kind: &apppb.Item_ToolCall{ToolCall: &apppb.ToolCall{
				CallId: id("node"), Tool: l.NodeTool, Title: l.NodeTool, NodeTool: l.NodeTool, Input: l.Input}}}}, true, nil
		}
		return []*apppb.Item{
			{Id: id("asked"), Kind: &apppb.Item_User{User: &apppb.UserMessage{Text: l.Text}}},
			{Id: id("ls"), Kind: &apppb.Item_ToolCall{ToolCall: &apppb.ToolCall{CallId: id("ls"), Tool: "Shell", Title: "ls", Kind: apppb.ToolKind_TOOL_KIND_EXECUTE}}},
			{Id: id("ls/result"), Kind: &apppb.Item_ToolResult{ToolResult: &apppb.ToolResult{CallId: id("ls"), Output: "apple pear"}}},
			{Id: id("report"), Kind: &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: "Looked into " + l.Text + ": two files."}}},
		}, true, nil
	}
	return nil, false, sc.Err()
}
