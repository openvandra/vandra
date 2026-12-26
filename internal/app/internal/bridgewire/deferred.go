package bridgewire

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"github.com/openvandra/vandra/internal/apppb"
)

// An Anthropic Messages request may defer tools: those marked
// defer_loading are not the model's until a tool result loads them by a
// tool_reference block, as Claude Code's tool search does. An engine takes
// tools only as offered: a deferred tool is offered once a result has
// loaded it, and that result says which it loaded.

// maxReferences bounds the tools a result is read to load.
const maxReferences = 64

// Deferred applies to turn, read from body, the tools body defers and
// the tool results that load them.
func Deferred(body []byte, turn *apppb.BridgeTurn) {
	if !bytes.Contains(body, []byte(`"defer_loading"`)) && !bytes.Contains(body, []byte(`"tool_reference"`)) {
		return
	}
	var req struct {
		Tools []struct {
			Name  string `json:"name"`
			Defer bool   `json:"defer_loading"`
		} `json:"tools"`
		Messages []struct {
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if json.Unmarshal(body, &req) != nil {
		return
	}
	loaded := map[string]bool{}
	loads := map[string][]string{}
	for _, m := range req.Messages {
		if !bytes.Contains(m.Content, []byte(`"tool_reference"`)) {
			continue
		}
		var blocks []struct {
			Type    string          `json:"type"`
			UseID   string          `json:"tool_use_id"`
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(m.Content, &blocks) != nil {
			continue
		}
		for _, b := range blocks {
			var refs []struct {
				Type string `json:"type"`
				Name string `json:"tool_name"`
			}
			if b.Type != "tool_result" || json.Unmarshal(b.Content, &refs) != nil {
				continue
			}
			for _, r := range refs {
				if r.Type == "tool_reference" && r.Name != "" && len(loads[b.UseID]) < maxReferences {
					loaded[r.Name] = true
					loads[b.UseID] = append(loads[b.UseID], r.Name)
				}
			}
		}
	}
	deferred := map[string]bool{}
	for _, t := range req.Tools {
		if t.Defer && !loaded[t.Name] {
			deferred[t.Name] = true
		}
	}
	turn.Tools = slices.DeleteFunc(turn.Tools, func(t *apppb.BridgeTool) bool { return deferred[t.GetName()] })
	for _, it := range turn.GetItems() {
		res := it.GetResult()
		if names := loads[res.GetCallId()]; res != nil && len(names) != 0 && res.GetText() == "" {
			res.Text = "Loaded: " + strings.Join(names, ", ")
		}
	}
}
