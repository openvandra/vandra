package claude

import (
	"encoding/base64"
	"encoding/json"
	"strings"

	"github.com/openvandra/vandra/internal/apppb"
)

// maxOutput bounds the tool output kept in an item; the agent's transcript
// keeps all of it.
const maxOutput = 64 << 10

// block is one content block of a message.
type block struct {
	Type     string          `json:"type"`
	Text     string          `json:"text"`
	Thinking string          `json:"thinking"`
	ID       string          `json:"id"`
	Name     string          `json:"name"`
	Input    json.RawMessage `json:"input"`
	UseID    string          `json:"tool_use_id"`
	Content  json.RawMessage `json:"content"`
	IsError  bool            `json:"is_error"`
	Source   *source         `json:"source"`
}

// source is an image block's picture.
type source struct {
	Type string `json:"type"`
	Data string `json:"data"`
}

// sourceImage is the image src holds, if it holds its bytes.
func sourceImage(src *source) *apppb.Image {
	if src == nil || src.Type != "base64" {
		return nil
	}
	data, err := base64.StdEncoding.DecodeString(src.Data)
	if err != nil {
		return nil
	}
	return &apppb.Image{Data: data}
}

// assistantItem maps a block of the agent's message to an item, or nil for
// a block with no item kind.
func assistantItem(id string, b block) *apppb.Item {
	switch b.Type {
	case "text":
		return agentText(id, b.Text)
	case "thinking":
		if b.Thinking == "" {
			return nil // redacted
		}
		return reasoning(id, b.Thinking)
	case "tool_use":
		if b.ID == "" {
			return nil
		}
		if it, ok := planCall(id, b); ok {
			return it
		}
		return &apppb.Item{Id: id, Kind: &apppb.Item_ToolCall{ToolCall: toolCall(b)}}
	}
	return nil
}

func reasoning(id, text string) *apppb.Item {
	return &apppb.Item{Id: id, Kind: &apppb.Item_Reasoning{Reasoning: &apppb.Reasoning{Text: text}}}
}

func toolCall(b block) *apppb.ToolCall {
	c := &apppb.ToolCall{
		CallId: b.ID,
		Tool:   b.Name,
		Title:  truncate(title(toolRequest{Tool: b.Name, Input: b.Input}), maxTitle),
		Kind:   toolKinds[b.Name],
	}
	if name, ok := strings.CutPrefix(b.Name, "mcp__vandra__"); ok {
		c.NodeTool = name
		c.Title = name
	}
	if len(b.Input) <= maxInput {
		c.Input = string(b.Input)
	} else {
		c.InputTruncated = true
	}
	return c
}

var toolKinds = map[string]apppb.ToolKind{
	"Read":         apppb.ToolKind_TOOL_KIND_READ,
	"Edit":         apppb.ToolKind_TOOL_KIND_EDIT,
	"MultiEdit":    apppb.ToolKind_TOOL_KIND_EDIT,
	"Write":        apppb.ToolKind_TOOL_KIND_EDIT,
	"NotebookEdit": apppb.ToolKind_TOOL_KIND_EDIT,
	"Glob":         apppb.ToolKind_TOOL_KIND_SEARCH,
	"Grep":         apppb.ToolKind_TOOL_KIND_SEARCH,
	"Bash":         apppb.ToolKind_TOOL_KIND_EXECUTE,
	"Monitor":      apppb.ToolKind_TOOL_KIND_EXECUTE,
	"WebFetch":     apppb.ToolKind_TOOL_KIND_FETCH,
	"WebSearch":    apppb.ToolKind_TOOL_KIND_FETCH,
	"Agent":        apppb.ToolKind_TOOL_KIND_DELEGATE,
	"Task":         apppb.ToolKind_TOOL_KIND_DELEGATE,
}

// toolResult maps a tool_result block, whose content is a string or a list
// of blocks of which text and images are kept; beside is what Claude Code
// keeps beside it, if known.
func toolResult(id string, b block, beside json.RawMessage) *apppb.Item {
	if b.UseID == "" {
		return nil
	}
	var out string
	var images []*apppb.Image
	if json.Unmarshal(b.Content, &out) != nil {
		var parts []block
		_ = json.Unmarshal(b.Content, &parts)
		var texts []string
		for _, p := range parts {
			switch p.Type {
			case "text":
				texts = append(texts, p.Text)
			case "image":
				if im := sourceImage(p.Source); im != nil {
					images = append(images, im)
				}
			}
		}
		out = strings.Join(texts, "\n")
	}
	if !b.IsError {
		if it := taskCreated(id, out); it != nil {
			return it
		}
	}
	r := &apppb.ToolResult{CallId: b.UseID, Error: b.IsError, Output: truncate(out, maxOutput), Images: images}
	if !b.IsError {
		r.Task = launchedTask(out, beside)
	}
	r.OutputTruncated = len(r.Output) < len(out)
	return &apppb.Item{Id: id, Kind: &apppb.Item_ToolResult{ToolResult: r}}
}
