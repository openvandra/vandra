package codex

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"slices"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

// maxToolCalls bounds the calls of the turn's tools under way at once.
const maxToolCalls = 16

// toolCall is a call of one of the turn's tools under way, with the
// requests for it, which Codex repeats when a connection resumes the thread.
type toolCall struct {
	cancel context.CancelFunc
	ids    []json.RawMessage
}

// dynamicTools offers tools to thread/start as one namespace.
func dynamicTools(tools []app.Tool) []any {
	functions := make([]any, 0, len(tools))
	for _, t := range tools {
		functions = append(functions, map[string]any{
			"type": "function", "name": t.Name, "description": t.Description, "inputSchema": t.Schema,
		})
	}
	return []any{map[string]any{
		"type": "namespace", "name": "vandra", "description": "Tools offered by Vandra", "tools": functions,
	}}
}

func hasCardTool(raw json.RawMessage) bool {
	var namespaces []struct {
		Name  string
		Tools []struct{ Name string }
	}
	if json.Unmarshal(raw, &namespaces) != nil {
		return false
	}
	for _, ns := range namespaces {
		if ns.Name != "vandra" {
			continue
		}
		for _, tool := range ns.Tools {
			if tool.Name == "ui_show" {
				return true
			}
		}
	}
	return false
}

// Codex freezes dynamic tools at thread/start. Resume and fork can take
// a per-thread MCP override, without changing the saved rollout or global config.
func (a *Agent) addCardServer(config map[string]any, thread string, tools []app.Tool) {
	if !slices.ContainsFunc(tools, func(t app.Tool) bool { return t.Name == "ui_show" }) {
		return
	}
	_, meta, ok := a.resolveUniqueRollout(thread)
	if !ok || meta.HasCards {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	config["mcp_servers.vandra_cards"] = map[string]any{"command": exe, "args": []string{"card-mcp"}}
}

// toolReply answers item/tool/call. Only the content reaches the model, so
// a failure's text says so; an error reply would reach it as a bare failure.
func toolReply(text string, success bool, images ...*apppb.BridgeImage) any {
	content := []any{toolContent{Type: "inputText", Text: text}}
	for _, img := range images {
		content = append(content, map[string]string{"type": "inputImage", "imageUrl": "data:" + img.GetMediaType() + ";base64," + base64.StdEncoding.EncodeToString(img.GetData())})
	}
	return struct {
		Content []any `json:"contentItems"`
		Success bool  `json:"success"`
	}{content, success}
}

// callTool runs a call of the turn's tools through Output.Call, once per
// call id, until the call's item completes or the turn ends.
func (t *turn) callTool(m message) {
	var p struct {
		CallID    string          `json:"callId"`
		Namespace string          `json:"namespace"`
		Tool      string          `json:"tool"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(m.Params, &p); err != nil {
		_ = t.r.respond(m.ID, toolReply("Error: "+err.Error(), false))
		return
	}
	if p.Namespace != "vandra" {
		_ = t.r.respond(m.ID, toolReply("Error: no tool "+p.Tool, false))
		return
	}
	if p.CallID == "" || isNull(p.Arguments) {
		_ = t.r.respond(m.ID, toolReply("Error: missing callId or arguments", false))
		return
	}
	t.callsMu.Lock()
	if call := t.calls[p.CallID]; call != nil {
		// Reconnects can repeat requests; bound their waiting request ids too.
		if len(call.ids) >= maxThreadBacklog {
			t.callsMu.Unlock()
			_ = t.r.respond(m.ID, toolReply("Error: too many tool requests under way", false))
			return
		}
		call.ids = append(call.ids, m.ID)
		t.callsMu.Unlock()
		return
	}
	if len(t.calls) >= maxToolCalls {
		t.callsMu.Unlock()
		_ = t.r.respond(m.ID, toolReply("Error: too many tool calls under way", false))
		return
	}
	ctx, cancel := context.WithCancel(app.WithCall(t.ctx, p.CallID))
	call := &toolCall{cancel: cancel, ids: []json.RawMessage{m.ID}}
	if t.calls == nil {
		t.calls = map[string]*toolCall{}
	}
	t.calls[p.CallID] = call
	t.callsMu.Unlock()
	t.askers.Go(func() {
		defer cancel()
		text, err := t.out.Call(ctx, p.Tool, p.Arguments)
		if err != nil {
			text = "Error: " + err.Error()
		}
		for {
			t.callsMu.Lock()
			if ctx.Err() != nil || len(call.ids) == 0 {
				if t.calls[p.CallID] == call {
					delete(t.calls, p.CallID)
				}
				t.callsMu.Unlock()
				return
			}
			ids := call.ids
			call.ids = nil
			t.callsMu.Unlock()
			for _, id := range ids {
				if ctx.Err() != nil {
					break
				}
				_ = t.r.send(ctx, map[string]any{"id": id, "result": toolReply(text, err == nil)})
			}
		}
	})
}

func (t *turn) cancelCall(id string) {
	t.callsMu.Lock()
	defer t.callsMu.Unlock()
	if call := t.calls[id]; call != nil {
		call.cancel()
		delete(t.calls, id)
	}
}

func (t *turn) stopCalls() {
	t.callsMu.Lock()
	defer t.callsMu.Unlock()
	for id, call := range t.calls {
		call.cancel()
		delete(t.calls, id)
	}
}
