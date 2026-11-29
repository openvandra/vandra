package codex

import (
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

const (
	// maxDiffs bounds the diff text of one file change item, over all its
	// files.
	maxDiffs = 4 * maxOutput
	// maxChanges bounds the files listed in one file change item.
	maxChanges = 256

	patchTool     = "apply_patch"
	webSearchTool = "web_search"
)

// done reports whether a status ends a tool use. The live and rollout
// sources spell statuses in different cases.
func done(status string) bool {
	return status != "" && status != "inProgress" && status != "in_progress"
}

func toolItems(call *apppb.ToolCall, finished, failed bool, output string) []*apppb.Item {
	items := []*apppb.Item{{Id: call.GetCallId(), Kind: &apppb.Item_ToolCall{ToolCall: call}}}
	if !finished {
		return items
	}
	r := &apppb.ToolResult{CallId: call.GetCallId(), Error: failed, Output: truncate(output, maxOutput)}
	r.OutputTruncated = len(r.Output) < len(output)
	return append(items, &apppb.Item{Id: resultID(call.GetCallId()), Kind: &apppb.Item_ToolResult{ToolResult: r}})
}

// setInput stores v as the call's input, as JSON with sorted keys so that
// both sources give the same text.
func setInput(c *apppb.ToolCall, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	if len(b) > maxInput {
		c.InputTruncated = true
		return
	}
	c.Input = string(b)
}

// fileChange is one file of a patch, as either source describes it.
type fileChange struct {
	path, kind, diff, move string
}

func patchItems(id, status string, changes []fileChange) []*apppb.Item {
	slices.SortFunc(changes, func(a, b fileChange) int { return strings.Compare(a.path, b.path) })
	call := &apppb.ToolCall{CallId: id, Tool: patchTool, Kind: apppb.ToolKind_TOOL_KIND_EDIT}
	var paths []string
	budget := maxDiffs
	for _, c := range changes[:min(len(changes), maxChanges)] {
		fc := &apppb.FileChange{Path: c.path, MovePath: c.move, Diff: truncate(c.diff, budget)}
		fc.DiffTruncated = len(fc.Diff) < len(c.diff)
		budget -= len(fc.Diff)
		switch c.kind {
		case "add":
			fc.Kind = apppb.FileChangeKind_FILE_CHANGE_KIND_ADD
		case "delete":
			fc.Kind = apppb.FileChangeKind_FILE_CHANGE_KIND_DELETE
		case "update":
			fc.Kind = apppb.FileChangeKind_FILE_CHANGE_KIND_UPDATE
		}
		call.Changes = append(call.Changes, fc)
		paths = append(paths, c.path)
	}
	call.Title = truncate(strings.Join(paths, ", "), maxTitle)
	return toolItems(call, done(status), status != "completed", "")
}

// mcpItems maps a call of an MCP server's tool, named the way Claude Code
// names such tools.
func mcpItems(id, server, tool, status string, args, result json.RawMessage, errText string) []*apppb.Item {
	call := &apppb.ToolCall{CallId: id, Tool: "mcp__" + server + "__" + tool, Title: truncate(server+": "+tool, maxTitle)}
	var input any
	if json.Unmarshal(args, &input) == nil && input != nil {
		setInput(call, input)
	}
	var r struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
			Data string `json:"data"`
		} `json:"content"`
	}
	_ = json.Unmarshal(result, &r)
	var texts []string
	var images []*apppb.Image
	for _, c := range r.Content {
		switch c.Type {
		case "text":
			texts = append(texts, c.Text)
		case "image":
			if data, err := base64.StdEncoding.DecodeString(c.Data); err == nil {
				images = append(images, &apppb.Image{Data: data})
			}
		}
	}
	output := strings.Join(texts, "\n")
	if output == "" {
		output = errText
	}
	items := toolItems(call, done(status), status == "failed" || errText != "", output)
	if res := items[len(items)-1].GetToolResult(); res != nil {
		res.Images = images
	}
	return items
}

// mcpError reads an MCP call's error, which one source gives as an object
// and may give as text.
func mcpError(raw json.RawMessage) string {
	var e struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(raw, &e) == nil && e.Message != "" {
		return e.Message
	}
	var s string
	_ = json.Unmarshal(raw, &s)
	return s
}

// webAction is what a web search did.
type webAction struct {
	Type    string `json:"type"`
	Query   string `json:"query"`
	URL     string `json:"url"`
	Pattern string `json:"pattern"`
}

func webSearchItems(id, query string, a *webAction, finished bool) []*apppb.Item {
	call := &apppb.ToolCall{CallId: id, Tool: webSearchTool, Kind: apppb.ToolKind_TOOL_KIND_FETCH}
	input := map[string]string{}
	switch {
	case a != nil && (a.Type == "openPage" || a.Type == "open_page"):
		input["url"] = a.URL
	case a != nil && (a.Type == "findInPage" || a.Type == "find_in_page"):
		input["url"], input["pattern"] = a.URL, a.Pattern
	default:
		if a != nil && a.Query != "" {
			query = a.Query
		}
		input["query"] = query
	}
	call.Title = truncate(strings.TrimSpace(input["query"]+input["pattern"]+" "+input["url"]), maxTitle)
	setInput(call, input)
	return toolItems(call, finished, false, "")
}
