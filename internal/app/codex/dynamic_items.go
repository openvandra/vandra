package codex

import (
	"encoding/json"
	"strings"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

type toolContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// dynamicItems maps a call of a tool the turn offered, named as MCP tools
// are, and as Claude Code names the same tools. The rollout's error text
// is left out: the live item has none.
func dynamicItems(id, namespace, tool, status string, args json.RawMessage, content []toolContent, success *bool) []*apppb.Item {
	call := &apppb.ToolCall{CallId: id, Tool: tool, Title: tool}
	if namespace != "" {
		call.Tool = "mcp__" + namespace + "__" + tool
	}
	if namespace == "vandra" {
		call.NodeTool = tool
	}
	var input any
	if json.Unmarshal(args, &input) == nil && input != nil {
		setInput(call, input)
	}
	var texts []string
	for _, c := range content {
		if c.Type == "inputText" {
			texts = append(texts, c.Text)
		}
	}
	return toolItems(call, done(status), status == "failed" || success != nil && !*success, strings.Join(texts, "\n"))
}
