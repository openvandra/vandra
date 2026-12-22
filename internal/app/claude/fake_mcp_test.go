package claude

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
)

type fakeMCPAnswer struct {
	id       string
	response json.RawMessage
}

func (f *fake) initialize(id string, raw json.RawMessage) {
	if d, err := time.ParseDuration(os.Getenv("VANDRA_FAKE_INIT_DELAY")); err == nil {
		time.Sleep(d)
	}
	var req struct {
		Servers []string `json:"sdkMcpServers"`
		Configs map[string]struct {
			Timeout               int  `json:"timeout"`
			DisableAutoBackground bool `json:"disableAutoBackground"`
		} `json:"sdkMcpServerConfigs"`
	}
	_ = json.Unmarshal(raw, &req)
	f.registerHooks(raw)
	if len(req.Servers) == 0 && (req.Servers != nil || req.Configs != nil) {
		os.Exit(5)
	}
	if len(req.Servers) != 0 {
		f.log("mcp registration " + string(raw))
		if len(req.Servers) != 1 || req.Servers[0] != "vandra" || req.Configs["vandra"].Timeout != 7200000 || !req.Configs["vandra"].DisableAutoBackground {
			os.Exit(5)
		}
		// The SDK handshake can precede the initialize control response.
		f.mcpExchange("initialize", json.RawMessage(`9007199254740993`), map[string]any{"protocolVersion": "2025-11-25"})
		f.mcpExchange("notifications/initialized", nil, nil)
		f.mcpExchange("tools/list", json.RawMessage(`"list"`), nil)
		f.mcpExchange("tools/call", json.RawMessage(`"idle"`), map[string]any{"name": "echo"})
	}
	f.write(map[string]any{"type": "control_response", "response": map[string]any{"subtype": "success", "request_id": id,
		"response": map[string]any{"account": json.RawMessage(os.Getenv("VANDRA_FAKE_ACCOUNT")), "work_in_flight": workInFlight(), "models": []any{
			map[string]any{"value": "default", "resolvedModel": "model-swift", "displayName": "Default", "supportedEffortLevels": []string{"low", "medium", "high"}},
			map[string]any{"value": "swift", "resolvedModel": "model-swift", "displayName": "Swift", "description": "A synthetic model", "supportedEffortLevels": []string{"low", "medium", "high"}},
			// A second row naming the same model, listed as its own.
			map[string]any{"value": "swift-latest", "resolvedModel": "model-swift", "displayName": "Swift latest"},
			// The small model its background requests name: listed as any other.
			map[string]any{"value": "haiku", "resolvedModel": "model-haiku", "displayName": "Haiku"},
			// Rows with no one model to name: never listed.
			map[string]any{"value": "opusplan", "resolvedModel": "model-swift", "displayName": "Plan"},
			map[string]any{"value": "__MIX_ROW__", "resolvedModel": "__MIX_ROW__", "displayName": "Mix"},
			map[string]any{"value": "unresolved", "displayName": "Unresolved"},
		}, "commands": []any{
			map[string]any{"name": "review", "description": "Review changes", "argumentHint": "[path]", "aliases": []string{"r"}, "builtin": true},
			17, map[string]any{"description": "Missing name"},
			map[string]any{"name": "notes", "description": "Summarize notes"},
		}}}})
}

func (f *fake) sendMCP(controlID, server, method string, id json.RawMessage, params any) {
	message := map[string]any{"jsonrpc": "2.0", "method": method}
	if id != nil {
		message["id"] = id
	}
	if params != nil {
		message["params"] = params
	}
	f.write(map[string]any{"type": "control_request", "request_id": controlID, "request": map[string]any{
		"subtype": "mcp_message", "server_name": server, "message": message,
	}})
}

func (f *fake) readMCP() fakeMCPAnswer {
	a := <-f.mcpAnswers
	var envelope struct {
		Reply struct {
			JSONRPC string `json:"jsonrpc"`
		} `json:"mcp_response"`
	}
	if json.Unmarshal(a.response, &envelope) != nil || envelope.Reply.JSONRPC != "2.0" {
		os.Exit(5)
	}
	f.log("mcp reply " + a.id + " " + string(a.response))
	return a
}

func (f *fake) mcpExchange(method string, id json.RawMessage, params any) {
	controlID := "mcp-" + method + "-" + newID()
	f.sendMCP(controlID, "vandra", method, id, params)
	a := f.readMCP()
	var envelope struct {
		Reply struct {
			ID json.RawMessage `json:"id"`
		} `json:"mcp_response"`
	}
	_ = json.Unmarshal(a.response, &envelope)
	if a.id != controlID || string(envelope.Reply.ID) != string(id) {
		os.Exit(5)
	}
}

func (f *fake) mcpTurn(prompt, msg string) {
	switch prompt {
	case "mcp-limit":
		ids := make([]string, maxMCPCalls+1)
		for i := range ids {
			ids[i] = "mcp-limit-" + fmt.Sprint(i)
			f.sendMCP(ids[i], "vandra", "tools/call", json.RawMessage(fmt.Sprint(i)), map[string]any{"name": "echo"})
		}
		a := f.readMCP()
		if a.id != ids[maxMCPCalls] {
			os.Exit(5)
		}
		for _, id := range ids[:maxMCPCalls] {
			f.write(map[string]any{"type": "control_cancel_request", "request_id": id})
		}
		for range maxMCPCalls {
			f.readMCP()
		}
	case "mcp-permission":
		f.ask("mcp__vandra__echo", map[string]any{"text": "hello"}, nil)
		f.ask("mcp__vandra__echo", nil, nil)
	case "mcp-unknown":
		f.mcpExchange("unsupported", json.RawMessage(`7`), nil)
		f.sendMCP("mcp-unknown-server", "elsewhere", "tools/list", json.RawMessage(`8`), nil)
		f.readMCP()
	case "mcp-fallback":
		f.mcpExchange("initialize", json.RawMessage(`null`), nil)
		f.mcpExchange("ping", json.RawMessage(`0`), nil)
		f.mcpExchange("tools/list", json.RawMessage(`"adopted-list"`), nil)
	default:
		name := "echo"
		args := any(map[string]any{"text": "hello"})
		if prompt == "mcp-no-args" {
			args = nil
		}
		if prompt == "mcp-unknown-tool" {
			name = "missing"
		}
		f.assistant(newID(), msg, map[string]any{"type": "tool_use", "id": "toolu_mcp", "name": "mcp__vandra__" + name, "input": args})
		id := "mcp-call-" + newID()
		f.sendMCP(id, "vandra", "tools/call", json.RawMessage(`"call"`), map[string]any{"name": name, "arguments": args})
		switch prompt {
		case "mcp-cancel", "mcp-control-cancel":
			// A ping confirms the reader has registered the call first.
			f.mcpExchange("ping", json.RawMessage(`"barrier"`), nil)
			if prompt == "mcp-cancel" {
				f.sendMCP("mcp-cancel", "vandra", "notifications/cancelled", nil, map[string]any{"requestId": "call"})
				// The cancellation ack and call result can arrive in either order.
				f.readMCP()
			} else {
				f.write(map[string]any{"type": "control_cancel_request", "request_id": id})
			}
		case "mcp-interrupt":
			<-f.interrupt
		case "mcp-exit":
			f.mcpExchange("ping", json.RawMessage(`"barrier"`), nil)
			f.log("mcp exiting")
			os.Exit(3)
		case "mcp-ended":
			f.mcpExchange("ping", json.RawMessage(`"barrier"`), nil)
			f.result("success", false, "")
			f.readMCP()
			return
		case "mcp-chatty":
			time.Sleep(200 * time.Millisecond)
			f.write(map[string]any{"type": "system", "subtype": "noise", "text": strings.Repeat("x", 4096)})
			f.log("mcp chattered")
		}
		f.readMCP()
		if prompt == "mcp-hang" {
			f.log("mcp answered")
			<-f.interrupt
		}
	}
	if prompt == "mcp-interrupt" || prompt == "mcp-hang" {
		f.result("error_during_execution", true, "")
	} else {
		f.result("success", false, "")
	}
}
