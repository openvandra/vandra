package pi

import (
	"bytes"
	"cmp"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

const (
	// maxText bounds an item's text; the session file keeps all of it.
	maxText = 256 << 10
	// maxOutput bounds a tool's output in an item.
	maxOutput = 64 << 10
	maxInput  = 64 << 10
	maxTitle  = 512
)

// Items are named after what both the stream and the session file say of
// a message: its role and its time, with a block's place in it. A message's
// entry id is not known while it streams.

func userID(at int64) string { return "u" + strconv.FormatInt(at, 10) }

func blockID(at int64, block int) string {
	return "a" + strconv.FormatInt(at, 10) + "." + strconv.Itoa(block)
}

// assistantAt reads the time of the assistant message an item id names.
func assistantAt(item string) (int64, bool) {
	rest, ok := strings.CutPrefix(item, "a")
	if !ok {
		return 0, false
	}
	at, _, _ := strings.Cut(rest, ".")
	n, err := strconv.ParseInt(at, 10, 64)
	return n, err == nil
}

// entry is a line of a session file.
type entry struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	ParentID  *string         `json:"parentId"`
	Timestamp string          `json:"timestamp"`
	Message   *message        `json:"message"`
	Summary   string          `json:"summary"`
	Name      string          `json:"name"`
	Cwd       string          `json:"cwd"`
	Content   json.RawMessage `json:"content"`
	Display   bool            `json:"display"`
}

// message is a message of pi's, in a session file or an event.
type message struct {
	Role         string          `json:"role"`
	Content      json.RawMessage `json:"content"`
	Timestamp    int64           `json:"timestamp"`
	Provider     string          `json:"provider"`
	Model        string          `json:"model"`
	Usage        *usage          `json:"usage"`
	StopReason   string          `json:"stopReason"`
	ErrorMessage string          `json:"errorMessage"`
	ToolCallID   string          `json:"toolCallId"`
	ToolName     string          `json:"toolName"`
	IsError      bool            `json:"isError"`
	Command      string          `json:"command"`
	Output       string          `json:"output"`
	ExitCode     *int            `json:"exitCode"`
	Display      bool            `json:"display"`
	Summary      string          `json:"summary"`
}

type usage struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cacheRead"`
	CacheWrite int64 `json:"cacheWrite"`
	// CacheWriteHour is the part of CacheWrite kept for an hour.
	CacheWriteHour int64 `json:"cacheWrite1h"`
}

// block is a part of a message's content.
type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	Data      string          `json:"data"`
	MimeType  string          `json:"mimeType"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

// blocks reads content, which may be a bare string.
func blocks(content json.RawMessage) []block {
	var s string
	if json.Unmarshal(content, &s) == nil {
		return []block{{Type: "text", Text: s}}
	}
	var bs []block
	_ = json.Unmarshal(content, &bs)
	return bs
}

func textOf(bs []block) (string, []*apppb.Image) {
	var texts []string
	var images []*apppb.Image
	for _, b := range bs {
		switch b.Type {
		case "text":
			texts = append(texts, b.Text)
		case "image":
			if data, err := base64.StdEncoding.DecodeString(b.Data); err == nil {
				images = append(images, &apppb.Image{Data: data})
			}
		}
	}
	return strings.Join(texts, "\n"), images
}

// LineTitle is the name a session entry gives its session, as pi's /name
// does.
func (*Agent) LineTitle(line []byte) string {
	var e struct {
		Type string `json:"type"`
		Name string `json:"name"`
	}
	if !bytes.Contains(line, []byte(`"session_info"`)) || json.Unmarshal(line, &e) != nil || e.Type != "session_info" {
		return ""
	}
	return e.Name
}

// Project maps one session entry to items: the user's prompts, the
// agent's text, thinking and tool calls, the tools' results, what was
// used, and compactions. Other entries have no item.
func (*Agent) Project(line []byte) ([]*apppb.Item, error) {
	var e entry
	if err := json.Unmarshal(line, &e); err != nil {
		return nil, err
	}
	var items []*apppb.Item
	switch e.Type {
	case "message":
		if e.Message != nil {
			items = messageItems(*e.Message)
		}
	case "compaction":
		items = []*apppb.Item{{Id: "e" + e.ID, Kind: &apppb.Item_Compaction{Compaction: &apppb.Compaction{Summary: truncate(e.Summary, maxText)}}}}
	case "branch_summary":
		items = []*apppb.Item{notice("e"+e.ID, "Earlier path: "+e.Summary, false)}
	case "custom_message":
		if text, _ := textOf(blocks(e.Content)); e.Display && text != "" {
			items = []*apppb.Item{notice("e"+e.ID, text, false)}
		}
	}
	if at, err := time.Parse(time.RFC3339Nano, e.Timestamp); err == nil {
		for _, it := range items {
			it.AtMs = at.UnixMilli()
		}
	}
	return items, nil
}

// messageItems maps a finished message.
func messageItems(m message) []*apppb.Item {
	switch m.Role {
	case "user":
		text, images := textOf(blocks(m.Content))
		return []*apppb.Item{{Id: userID(m.Timestamp), Kind: &apppb.Item_User{User: &apppb.UserMessage{Text: truncate(text, maxText), Images: images}}}}
	case "assistant":
		return assistantItems(m)
	case "toolResult":
		text, images := textOf(blocks(m.Content))
		return []*apppb.Item{{Id: "r" + m.ToolCallID, Kind: &apppb.Item_ToolResult{ToolResult: &apppb.ToolResult{
			CallId: m.ToolCallID, Error: m.IsError, Output: truncate(text, maxOutput),
			OutputTruncated: len(text) > maxOutput, Images: images,
		}}}}
	case "bashExecution":
		text := "$ " + m.Command
		if m.Output != "" {
			text += "\n" + m.Output
		}
		failed := m.ExitCode != nil && *m.ExitCode != 0
		return []*apppb.Item{notice("b"+strconv.FormatInt(m.Timestamp, 10), truncate(text, maxOutput), failed)}
	case "custom":
		if text, _ := textOf(blocks(m.Content)); m.Display && text != "" {
			return []*apppb.Item{notice("c"+strconv.FormatInt(m.Timestamp, 10), truncate(text, maxText), false)}
		}
	}
	return nil
}

func assistantItems(m message) []*apppb.Item {
	var items []*apppb.Item
	for i, b := range blocks(m.Content) {
		if it := blockItem(blockID(m.Timestamp, i), b); it != nil {
			items = append(items, it)
		}
	}
	at := "a" + strconv.FormatInt(m.Timestamp, 10)
	switch m.StopReason {
	case "aborted":
		items = append(items, &apppb.Item{Id: at + ".stop", Kind: &apppb.Item_Interruption{Interruption: &apppb.Interruption{}}})
	case "error":
		items = append(items, notice(at+".error", cmp.Or(m.ErrorMessage, "The model failed."), true))
	}
	if u := m.Usage; u != nil && (u.Input|u.Output|u.CacheRead|u.CacheWrite) != 0 {
		items = append(items, &apppb.Item{Id: "usage:" + requestID(m), Kind: &apppb.Item_Usage{Usage: &apppb.Usage{
			Input: u.Input, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite, Output: u.Output,
		}}})
	}
	return items
}

// blockItem maps a block of an assistant message, finished or not.
func blockItem(id string, b block) *apppb.Item {
	switch b.Type {
	case "text":
		if b.Text == "" {
			return nil
		}
		return &apppb.Item{Id: id, Kind: &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: truncate(b.Text, maxText)}}}
	case "thinking":
		if strings.TrimSpace(b.Thinking) == "" {
			return nil
		}
		return &apppb.Item{Id: id, Kind: &apppb.Item_Reasoning{Reasoning: &apppb.Reasoning{Text: truncate(b.Thinking, maxText)}}}
	case "toolCall":
		return toolCallItem(id, b.ID, b.Name, b.Arguments)
	}
	return nil
}

func toolCallItem(id, call, name string, args json.RawMessage) *apppb.Item {
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	c := &apppb.ToolCall{CallId: call, Tool: name, Title: truncate(callTitle(name, args), maxTitle), Kind: toolKind(name),
		Input: truncate(string(args), maxInput), InputTruncated: len(args) > maxInput}
	if node, ok := strings.CutPrefix(name, toolPrefix); ok {
		c.NodeTool, c.Tool = node, node
	}
	return &apppb.Item{Id: id, Kind: &apppb.Item_ToolCall{ToolCall: c}}
}

func toolKind(name string) apppb.ToolKind {
	switch name {
	case "read":
		return apppb.ToolKind_TOOL_KIND_READ
	case "edit", "write":
		return apppb.ToolKind_TOOL_KIND_EDIT
	case "grep", "find", "ls":
		return apppb.ToolKind_TOOL_KIND_SEARCH
	case "bash", "powershell":
		return apppb.ToolKind_TOOL_KIND_EXECUTE
	}
	return apppb.ToolKind_TOOL_KIND_UNSPECIFIED
}

// callTitle sums up a use of a tool: its command, path or pattern.
func callTitle(name string, args json.RawMessage) string {
	var a struct {
		Command string `json:"command"`
		Path    string `json:"path"`
		Pattern string `json:"pattern"`
	}
	_ = json.Unmarshal(args, &a)
	switch {
	case a.Command != "":
		return a.Command
	case a.Pattern != "" && a.Path != "":
		return fmt.Sprintf("%s in %s", a.Pattern, a.Path)
	case a.Pattern != "":
		return a.Pattern
	case a.Path != "":
		return a.Path
	}
	return strings.TrimPrefix(name, toolPrefix)
}

func notice(id, text string, failed bool) *apppb.Item {
	return &apppb.Item{Id: id, Kind: &apppb.Item_Notice{Notice: &apppb.Notice{Text: truncate(text, maxText), Error: failed}}}
}

// truncate cuts s to at most n bytes, on a rune boundary.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}
