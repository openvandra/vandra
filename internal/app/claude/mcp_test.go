package claude

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app"
)

func nodeTools() []app.Tool {
	return []app.Tool{
		{Name: "echo", Description: "Echo text", Schema: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}},"required":["text"]}`)},
		{Name: "empty", Description: "No arguments"},
	}
}

func (h *harness) mcpReplies(prefix string) []mcpReply {
	h.t.Helper()
	var replies []mcpReply
	for _, line := range h.logLines() {
		if !strings.HasPrefix(line, "mcp reply "+prefix) {
			continue
		}
		_, raw, _ := strings.Cut(strings.TrimPrefix(line, "mcp reply "), " ")
		var envelope struct {
			Reply mcpReply `json:"mcp_response"`
		}
		if err := json.Unmarshal([]byte(raw), &envelope); err != nil {
			h.t.Fatal(err)
		}
		replies = append(replies, envelope.Reply)
	}
	return replies
}

func (h *harness) mcpCallResult(want string, failed bool) {
	h.t.Helper()
	replies := h.mcpReplies("mcp-call-")
	if len(replies) != 1 {
		h.t.Fatalf("call replies: %+v; log: %q", replies, h.logLines())
	}
	r := replies[0]
	if string(r.ID) != `"call"` || r.Error != nil || !reflect.DeepEqual(r.Result, mcpResult(want, failed)) {
		h.t.Fatalf("call reply: %+v", r)
	}
}

func TestMCPHandshakeBeforeInitializeCompletes(t *testing.T) {
	h := newHarness(t)
	h.ref.Tools = nodeTools()
	if _, err := h.turn(ctx(t), "hello"); err != nil {
		t.Fatal(err)
	}
	init := h.mcpReplies("mcp-initialize-")
	want := map[string]any{
		"protocolVersion": "2025-11-25", "capabilities": map[string]any{"tools": map[string]any{}},
		"serverInfo": map[string]any{"name": "vandra", "version": "1"},
	}
	if len(init) != 1 || string(init[0].ID) != "9007199254740993" || !reflect.DeepEqual(init[0].Result, want) {
		t.Fatalf("initialize reply: %+v", init)
	}
	initialized := h.mcpReplies("mcp-notifications/initialized-")
	if len(initialized) != 1 || len(initialized[0].ID) != 0 || !reflect.DeepEqual(initialized[0].Result, map[string]any{}) {
		t.Fatalf("notification ack: %+v", initialized)
	}
	list := h.mcpReplies("mcp-tools/list-")
	if len(list) != 1 {
		t.Fatalf("tools/list: %+v", list)
	}
	b, _ := json.Marshal(list[0].Result)
	var result struct {
		Tools []mcpTool `json:"tools"`
	}
	_ = json.Unmarshal(b, &result)
	wantTools := []mcpTool{
		{Name: "echo", Description: "Echo text", InputSchema: json.RawMessage(`{"properties":{"text":{"type":"string"}},"required":["text"],"type":"object"}`)},
		{Name: "empty", Description: "No arguments", InputSchema: json.RawMessage(`{"type":"object"}`)},
	}
	if !reflect.DeepEqual(result.Tools, wantTools) {
		t.Fatalf("tools/list: %s", b)
	}
	idle := h.mcpReplies("mcp-tools/call-")
	if len(idle) != 1 || !reflect.DeepEqual(idle[0].Result, mcpResult("no turn is running", true)) {
		t.Fatalf("idle call: %+v", idle)
	}
	if _, err := h.turn(ctx(t), "mcp-fallback"); err != nil {
		t.Fatal(err)
	}
	init = h.mcpReplies("mcp-initialize-")
	if len(init) != 2 || string(init[1].ID) != "null" || init[1].Result.(map[string]any)["protocolVersion"] != "2025-06-18" {
		t.Fatalf("fallback initialize: %+v", init)
	}
}

func TestMCPCallsOutputAndReturnsTextOrError(t *testing.T) {
	for _, tc := range []struct {
		prompt string
		failed bool
		args   string
	}{
		{prompt: "mcp-call", args: `{"text":"hello"}`},
		{prompt: "mcp-call", failed: true, args: `{"text":"hello"}`},
		{prompt: "mcp-no-args", args: `{}`},
	} {
		t.Run(tc.prompt+"/"+tc.args+"/"+map[bool]string{false: "success", true: "error"}[tc.failed], func(t *testing.T) {
			h := newHarness(t)
			h.ref.Tools = nodeTools()
			r := &recorder{h: h, call: func(context.Context, string, json.RawMessage) (string, error) {
				if tc.failed {
					return "ignored", errors.New("synthetic failure")
				}
				return "tool text", nil
			}}
			if err := h.agent.Turn(ctx(t), h.ref, app.Prompt{Text: tc.prompt}, r); err != nil {
				t.Fatal(err)
			}
			if len(r.calls) != 1 || r.calls[0].tool != "echo" || string(r.calls[0].args) != tc.args {
				t.Fatalf("calls: %+v", r.calls)
			}
			text := "tool text"
			if tc.failed {
				text = "synthetic failure"
			}
			h.mcpCallResult(text, tc.failed)
			if !slices.ContainsFunc(r.got, func(s string) bool { return strings.Contains(s, "=call:toolu_mcp:mcp__vandra__echo:") }) {
				t.Fatalf("MCP call not projected: %q", r.got)
			}
		})
	}
}

func TestMCPCallCancellation(t *testing.T) {
	for _, prompt := range []string{"mcp-interrupt", "mcp-cancel", "mcp-control-cancel", "mcp-ended", "mcp-exit"} {
		t.Run(prompt, func(t *testing.T) {
			h := newHarness(t)
			h.ref.Tools = nodeTools()
			c, cancel := context.WithCancel(ctx(t))
			defer cancel()
			r := &recorder{h: h, call: func(callCtx context.Context, _ string, _ json.RawMessage) (string, error) {
				if prompt == "mcp-interrupt" {
					cancel()
				}
				<-callCtx.Done()
				return "", callCtx.Err()
			}}
			err := h.agent.Turn(c, h.ref, app.Prompt{Text: prompt}, r)
			switch prompt {
			case "mcp-interrupt":
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("interrupt: %v", err)
				}
			case "mcp-exit":
				if err == nil {
					t.Fatal("exited process succeeded")
				}
			default:
				if err != nil {
					t.Fatal(err)
				}
			}
			if len(r.calls) != 1 || !r.calls[0].cancelled {
				t.Fatalf("calls: %+v", r.calls)
			}
			if prompt != "mcp-exit" && prompt != "mcp-ended" {
				h.mcpCallResult(context.Canceled.Error(), true)
			}
			if prompt != "mcp-exit" {
				if _, err := h.turn(ctx(t), "after"); err != nil {
					t.Fatalf("process unusable after cancellation: %v", err)
				}
			}
		})
	}
}

func TestMCPPermissionsDoNotAskInAnyMode(t *testing.T) {
	for _, mode := range []string{"default", "acceptEdits", "plan", "bypassPermissions"} {
		t.Run(mode, func(t *testing.T) {
			h := newHarness(t)
			h.ref.Tools, h.ref.Permission = nodeTools(), mode
			if _, err := h.turn(ctx(t), "mcp-permission"); err != nil {
				t.Fatal(err)
			}
			if h.askedYet() {
				t.Fatalf("asked for a Node tool: %v", h.asked)
			}
			log := h.logLines()
			if !slices.Contains(log, `answer {"behavior":"allow","updatedInput":{"text":"hello"}}`) || !slices.Contains(log, `answer {"behavior":"allow","updatedInput":{}}`) {
				t.Fatalf("answers: %q", log)
			}
		})
	}
}

func TestMCPUnknownMethodServerAndTool(t *testing.T) {
	h := newHarness(t)
	h.ref.Tools = nodeTools()
	if _, err := h.turn(ctx(t), "mcp-unknown"); err != nil {
		t.Fatal(err)
	}
	for _, prefix := range []string{"mcp-unsupported-", "mcp-unknown-server"} {
		r := h.mcpReplies(prefix)
		if len(r) != 1 || r[0].Error == nil || r[0].Error.Code != -32601 || r[0].Error.Message != "Method not found" {
			t.Fatalf("%s: %+v", prefix, r)
		}
	}
	r := &recorder{h: h}
	if err := h.agent.Turn(ctx(t), h.ref, app.Prompt{Text: "mcp-unknown-tool"}, r); err != nil {
		t.Fatal(err)
	}
	if len(r.calls) != 0 {
		t.Fatalf("called an unknown tool: %+v", r.calls)
	}
	h.mcpCallResult("no tool missing", true)
}

func TestMCPToolsChangeRestartsKeptProcess(t *testing.T) {
	h := newHarness(t)
	h.ref.Tools = nodeTools()
	turn := func() {
		t.Helper()
		if _, err := h.turn(ctx(t), "hello"); err != nil {
			t.Fatal(err)
		}
	}
	turn()
	turn()
	h.ref.Tools[0].Description = "Changed description"
	turn()
	h.ref.Tools[0].Schema = json.RawMessage(`{"type":"object"}`)
	turn()
	h.ref.Tools = nil
	turn()
	launches := 0
	for _, line := range h.logLines() {
		if strings.Contains(line, "--input-format") {
			launches++
		}
	}
	if launches != 4 {
		t.Fatalf("launches = %d; log %q", launches, h.logLines())
	}
}
