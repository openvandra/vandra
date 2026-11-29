package claude

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
)

func TestMCPRoutesWithoutATurnListener(t *testing.T) {
	p := newProcess(nil)
	p.mcp.tools = nodeTools()
	for _, tc := range []struct {
		server  string
		method  string
		id      string
		params  string
		result  any
		code    int
		serving bool
	}{
		{server: "vandra", method: "initialize", id: "9007199254740993", result: map[string]any{
			"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "vandra", "version": "1"},
		}},
		{server: "vandra", method: "ping", id: `"ping"`, result: map[string]any{}},
		{server: "vandra", method: "notifications/initialized", result: map[string]any{}},
		{server: "vandra", method: "tools/call", params: `{"name":"echo"}`, result: map[string]any{}},
		{server: "vandra", method: "notifications/cancelled", params: `{"requestId":"missing"}`, result: map[string]any{}},
		{server: "vandra", method: "unsupported", id: "null", code: -32601},
		{server: "other", method: "ping", id: "0", code: -32601},
		{server: "vandra", method: "tools/call", id: "1", params: `{"name":"echo"}`, result: mcpResult("no turn is running", true)},
		{server: "vandra", method: "tools/call", id: "2", params: `{"name":"echo","arguments":[]}`, code: -32602, serving: true},
	} {
		t.Run(tc.server+"/"+tc.method+"/"+tc.id, func(t *testing.T) {
			if tc.serving {
				defer p.serve(context.Background(), nil, nil)()
			}
			raw, err := json.Marshal(map[string]any{"subtype": "mcp_message", "server_name": tc.server,
				"message": mcpMessage{ID: json.RawMessage(tc.id), Method: tc.method, Params: json.RawMessage(tc.params)},
			})
			if err != nil {
				t.Fatal(err)
			}
			if !p.mcpFrame(frame{Type: "control_request", RequestID: "control", Request: raw}, nil) {
				t.Fatal("MCP request went to the turn")
			}
			r := <-p.mcp.replies
			if r.requestID != "control" || r.reply.JSONRPC != "2.0" || string(r.reply.ID) != tc.id || !reflect.DeepEqual(r.reply.Result, tc.result) {
				t.Fatalf("reply: %+v", r)
			}
			if tc.code != 0 && (r.reply.Error == nil || r.reply.Error.Code != tc.code) || tc.code == 0 && r.reply.Error != nil {
				t.Fatalf("error: %+v", r.reply.Error)
			}
		})
	}
}

func TestMCPCancellationMatchesBothIDs(t *testing.T) {
	for _, kind := range []string{"notification", "control", "exit", "turn"} {
		t.Run(kind, func(t *testing.T) {
			p := newProcess(nil)
			stop := p.serve(context.Background(), nil, nil)
			c, cancel := context.WithCancel(p.mcp.turn.ctx)
			defer cancel()
			other, cancelOther := context.WithCancel(p.mcp.turn.ctx)
			defer cancelOther()
			p.mcp.calls["control"] = &mcpCall{id: json.RawMessage(`9007199254740993`), cancel: cancel}
			p.mcp.calls["other"] = &mcpCall{id: json.RawMessage(`"9007199254740993"`), cancel: cancelOther}
			switch kind {
			case "notification":
				p.mcpFrame(frame{Type: "control_request", RequestID: "cancel", Request: json.RawMessage(`{"subtype":"mcp_message","server_name":"vandra","message":{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":9007199254740993}}}`)}, nil)
			case "control":
				if p.mcpFrame(frame{Type: "control_cancel_request", RequestID: "control"}, nil) {
					t.Fatal("control cancellation must also reach the turn")
				}
			case "exit":
				p.cancelMCPCalls()
			case "turn":
				stop()
			}
			if c.Err() != context.Canceled {
				t.Fatal("matching call was not cancelled")
			}
			if (kind == "notification" || kind == "control") && other.Err() != nil {
				t.Fatal("unrelated call was cancelled")
			}
			if kind != "turn" {
				stop()
			}
		})
	}
}

func TestMCPListPreservesToolSchemas(t *testing.T) {
	p := newProcess(nil)
	p.mcp.tools = nodeTools()
	r := p.mcpHandshake(mcpMessage{Method: "tools/list", ID: json.RawMessage(`"list"`)})
	tools := r.Result.(map[string]any)["tools"].([]mcpTool)
	if len(tools) != 2 || tools[0].Name != "echo" || tools[0].Description != "Echo text" || string(tools[0].InputSchema) != string(p.mcp.tools[0].Schema) || string(tools[1].InputSchema) != `{"type":"object"}` {
		t.Fatalf("listed tools: %+v", tools)
	}
}
