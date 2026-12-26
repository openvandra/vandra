package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/bridgewire"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func parseFront(t *testing.T, path, body string) *apppb.BridgeTurn {
	t.Helper()
	r := httptest.NewRequest("POST", path, nil)
	w := httptest.NewRecorder()
	var turn *apppb.BridgeTurn
	f, _ := frontFor(path, r)
	f.serve(w, r, []byte(body), func(_ context.Context, in *apppb.BridgeTurn, _ func(*apppb.BridgeEvent) error) error {
		turn = in
		return nil
	})
	if turn == nil {
		t.Fatalf("request rejected: %d %s", w.Code, w.Body)
	}
	return turn
}

const claudeRequest = `{
  "model":"claude-synthetic", "stream":true, "max_tokens":8192,
  "system":[{"type":"text","text":"You are a coding assistant.","cache_control":{"type":"ephemeral"}},
            {"type":"text","text":"Use the provided tools."}],
  "metadata":{"user_id":"{\"device_id\":\"synthetic-device\",\"account_uuid\":\"synthetic-account\",\"session_id\":\"synthetic-session\"}"},
  "thinking":{"type":"enabled","budget_tokens":8192},
  "tools":[
    {"name":"Bash","description":"Run a command","input_schema": {"type": "object", "properties": {"command": {"type": "string"}}}},
    {"type":"custom","name":"Read","description":"Read a file","input_schema":{"type":"object","properties":{"file_path":{"type":"string"}}}},
    {"type":"web_search_20250305","name":"web_search"}
  ],
  "messages":[
    {"role":"user","content":[{"type":"text","text":"Inspect the sample."},
      {"type":"image","source":{"type":"base64","media_type":"image/png","data":"AQID"}}]},
    {"role":"assistant","content":[
      {"type":"thinking","thinking":"I should inspect it.","signature":"synthetic-signature"},
      {"type":"redacted_thinking","data":"opaque"},
      {"type":"text","text":"I will read it."},
      {"type":"tool_use","id":"call_synthetic","name":"Read","input": { "file_path": "sample.txt" }}
    ]},
    {"role":"user","content":[
      {"type":"tool_result","tool_use_id":"call_synthetic","content":[{"type":"text","text":"first line"},{"type":"text","text":"second line"}]},
      {"type":"text","text":"Explain it."}
    ]},
    {"role":"system","content":"The date changed."}
  ]
}`

func TestParseClaudeRequest(t *testing.T) {
	got := parseFront(t, "/v1/messages", claudeRequest)
	want := &apppb.BridgeTurn{
		Conversation: "synthetic-session", Model: "claude-synthetic", MaxTokens: 8192, Effort: "medium",
		System: "You are a coding assistant.\n\nUse the provided tools.",
		Tools: []*apppb.BridgeTool{
			{Name: "Bash", Description: "Run a command", Schema: `{"type":"object","properties":{"command":{"type":"string"}}}`},
			{Name: "Read", Description: "Read a file", Schema: `{"type":"object","properties":{"file_path":{"type":"string"}}}`},
		},
		Items: []*apppb.BridgeItem{
			{Kind: &apppb.BridgeItem_User{User: "Inspect the sample."}},
			{Kind: &apppb.BridgeItem_Image{Image: &apppb.BridgeImage{MediaType: "image/png", Data: []byte{1, 2, 3}}}},
			{Kind: &apppb.BridgeItem_Thinking{Thinking: &apppb.BridgeThinking{Text: "I should inspect it.", Signature: "synthetic-signature"}}},
			{Kind: &apppb.BridgeItem_Assistant{Assistant: "I will read it."}},
			{Kind: &apppb.BridgeItem_Call{Call: &apppb.BridgeToolCall{Id: "call_synthetic", Name: "Read", Arguments: `{"file_path":"sample.txt"}`}}},
			{Kind: &apppb.BridgeItem_Result{Result: &apppb.BridgeToolResult{CallId: "call_synthetic", Text: "first line\nsecond line"}}},
			{Kind: &apppb.BridgeItem_User{User: "Explain it."}},
			{Kind: &apppb.BridgeItem_User{User: "The date changed."}},
		},
	}
	if !proto.Equal(got, want) {
		t.Fatalf("turn = %v\nwant = %v", got, want)
	}
}

const codexRequest = `{
  "model":"synthetic-model", "stream":true, "store":false,
  "reasoning":{"effort":"minimal","summary":"auto"},
  "prompt_cache_key":"synthetic-thread", "max_output_tokens":4096,
  "input":[
    {"type":"message","role":"developer","content":[{"type":"input_text","text":"Base instructions"}]},
    {"type":"message","role":"developer","content":[{"type":"input_text","text":"Additional instructions"}]},
    {"type":"message","role":"user","content":[{"type":"input_text","text":"Environment context"}]},
    {"type":"message","role":"user","content":[{"type":"input_text","text":"Look at this"},{"type":"input_image","image_url":"data:image/png;base64,cG5n"}]},
    {"type":"reasoning","summary":[{"type":"summary_text","text":"First"},{"type":"summary_text","text":"Second"}],"encrypted_content":"opaque-signature"},
    {"type":"function_call","call_id":"echo-call","namespace":"mcp__echo","name":"echo","arguments":"{\"text\":\"hi\"}"},
    {"type":"function_call_output","call_id":"echo-call","output":"echo: hi"},
    {"type":"custom_tool_call","call_id":"patch-call","name":"apply_patch","input":"*** Begin Patch"},
    {"type":"custom_tool_call_output","call_id":"patch-call","output":[{"type":"input_text","text":"Applied"},{"type":"input_text","text":"OK"}]},
    {"type":"function_call_output","call_id":"orphan","output":"drop this"},
    {"type":"web_search_call","id":"skipped-search"},
    {"type":"message","role":"developer","content":[{"type":"input_text","text":"Later instructions"}]}
  ],
  "tools":[
    {"type":"function","name":"exec_command","description":"Run a command","strict":false,"parameters":{"type":"object","properties":{"cmd":{"type":"string"}}}},
    {"type":"custom","name":"apply_patch","description":"Apply a patch","format":{"type":"grammar","syntax":"lark","definition":"start: patch"}},
    {"type":"namespace","name":"mcp__echo","tools":[{"type":"function","name":"echo","description":"Echo"}]},
    {"type":"web_search"}
  ]
}`

func TestParseCodexRequest(t *testing.T) {
	turn := parseFront(t, "/v1/responses", codexRequest)
	want := &apppb.BridgeTurn{
		Model: "synthetic-model", Effort: "minimal", Conversation: "synthetic-thread", MaxTokens: 4096,
		System: "Base instructions\n\nAdditional instructions",
		Items: []*apppb.BridgeItem{
			{Kind: &apppb.BridgeItem_User{User: "Environment context"}},
			{Kind: &apppb.BridgeItem_User{User: "Look at this"}},
			{Kind: &apppb.BridgeItem_Image{Image: &apppb.BridgeImage{MediaType: "image/png", Data: []byte("png")}}},
			{Kind: &apppb.BridgeItem_Thinking{Thinking: &apppb.BridgeThinking{Text: "First\n\nSecond", Signature: "opaque-signature"}}},
			{Kind: &apppb.BridgeItem_Call{Call: &apppb.BridgeToolCall{Id: "echo-call", Name: "mcp__echo__echo", Arguments: `{"text":"hi"}`}}},
			{Kind: &apppb.BridgeItem_Result{Result: &apppb.BridgeToolResult{CallId: "echo-call", Text: "echo: hi"}}},
			{Kind: &apppb.BridgeItem_Call{Call: &apppb.BridgeToolCall{Id: "patch-call", Name: "apply_patch", Arguments: `{"input":"*** Begin Patch"}`}}},
			{Kind: &apppb.BridgeItem_Result{Result: &apppb.BridgeToolResult{CallId: "patch-call", Text: "Applied\nOK"}}},
			{Kind: &apppb.BridgeItem_User{User: "Later instructions"}},
		},
		Tools: []*apppb.BridgeTool{
			{Name: "exec_command", Description: "Run a command", Schema: `{"type":"object","properties":{"cmd":{"type":"string"}}}`},
			{Name: "apply_patch", Description: "Apply a patch\n\nInput format (lark grammar):\nstart: patch", Schema: `{"type":"object","properties":{"input":{"type":"string"}},"required":["input"]}`},
			{Name: "mcp__echo__echo", Description: "Echo", Schema: `{"type":"object","properties":{}}`},
		},
	}
	if !proto.Equal(turn, want) {
		t.Fatalf("turn:\n%v\nwant:\n%v", turn, want)
	}
}

func TestFrontRejectsAmbiguousRequests(t *testing.T) {
	for _, tt := range []struct{ path, body string }{
		{"/v1/messages", `{"model":"a","model":"b","messages":[{"role":"user","content":"hi"}]}`},
		{"/v1/responses", `{"model":"a","stream":true,"stream":false,"input":"hi"}`},
		{"/v1/messages", `{"model":"a","messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"!"}}]}]}`},
		{"/v1/responses", `{"model":"a","input":[{"role":"user","content":[{"type":"input_image","image_url":"https://example.invalid/image.png"}]}]}`},
		{"/v1/responses", `{"model":"a","input":"hi","tools":[{"type":"function","name":"n__echo"},{"type":"namespace","name":"n","description":"N","tools":[{"type":"function","name":"echo"}]}]}`},
	} {
		t.Run(tt.path+tt.body[:12], func(t *testing.T) {
			r := httptest.NewRequest("POST", tt.path, nil)
			w := httptest.NewRecorder()
			f, _ := frontFor(tt.path, r)
			called := false
			f.serve(w, r, []byte(tt.body), func(context.Context, *apppb.BridgeTurn, func(*apppb.BridgeEvent) error) error {
				called = true
				return nil
			})
			if called || w.Code != 400 {
				t.Fatalf("called=%v, status=%d: %s", called, w.Code, w.Body)
			}
		})
	}
}

// A Codex request's namespace tools reach the engine by qualified names,
// two servers' tools of one name and a tool named like a built-in kept
// apart, and the engine's calls go back naming their namespace.
func TestFrontNamespaceRoundTrip(t *testing.T) {
	body := `{"model":"m","input":[
	  {"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]},
	  {"type":"function_call","call_id":"c0","namespace":"mcp__docs","name":"search","arguments":"{}"},
	  {"type":"function_call_output","call_id":"c0","namespace":"mcp__docs","output":"none"}],
	  "tools":[
	    {"type":"function","name":"exec","parameters":{"type":"object"}},
	    {"type":"namespace","name":"mcp__docs","description":"Docs","tools":[{"type":"function","name":"search","parameters":{"type":"object"}}]},
	    {"type":"namespace","name":"mcp__web","description":"Web","tools":[{"type":"function","name":"search","parameters":{"type":"object"}},{"type":"function","name":"exec","parameters":{"type":"object"}}]}]}`
	r := httptest.NewRequest("POST", "/v1/responses", nil)
	w := httptest.NewRecorder()
	f, _ := frontFor("/v1/responses", r)
	var tools []string
	var history *apppb.BridgeToolCall
	f.serve(w, r, []byte(body), func(_ context.Context, turn *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error {
		for _, tl := range turn.GetTools() {
			tools = append(tools, tl.GetName())
		}
		history = turn.GetItems()[1].GetCall()
		for _, c := range []*apppb.BridgeToolCall{{Id: "c1", Name: "mcp__web__search", Arguments: `{}`}, {Id: "c2", Name: "mcp__docs__search", Arguments: `{}`}, {Id: "c3", Name: "exec", Arguments: `{}`}} {
			if err := send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Call{Call: c}}); err != nil {
				return err
			}
		}
		return send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Stop{Stop: &apppb.BridgeStop{Reason: apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL}}})
	})
	if got := fmt.Sprint(tools); got != "[exec mcp__docs__search mcp__web__search mcp__web__exec]" {
		t.Fatalf("tools %s: %s", got, w.Body)
	}
	if history.GetName() != "mcp__docs__search" {
		t.Fatalf("history call %v", history)
	}
	var resp struct {
		Output []struct{ Type, Name, Namespace string }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || len(resp.Output) != 3 {
		t.Fatalf("%v %s", err, w.Body)
	}
	for i, want := range [][2]string{{"search", "mcp__web"}, {"search", "mcp__docs"}, {"exec", ""}} {
		if o := resp.Output[i]; o.Name != want[0] || o.Namespace != want[1] {
			t.Errorf("output %d = %+v, want %v", i, o, want)
		}
	}
}

// A Messages request names the model as picked, with its long-context
// beta: a bridged Claude Code sends "opus" as "opus", untranslated, and
// "opus[1m]" as "opus" and the beta; a background request "haiku". The
// turn carries each as the person or Claude Code named it.
func TestClaudeRequestNamesTheModelPicked(t *testing.T) {
	for _, c := range []struct{ model, betas, want string }{
		{"opus", "interleaved-thinking-2025-05-14", "opus"},
		{"opus", "interleaved-thinking-2025-05-14," + bridgewire.LongContextBeta, "opus[1m]"},
		{"haiku", "", "haiku"},
		{"claude-synthetic", bridgewire.LongContextBeta, "claude-synthetic[1m]"},
	} {
		r := httptest.NewRequest("POST", "/v1/messages", nil)
		r.Header.Set("anthropic-beta", c.betas)
		var got string
		f, _ := frontFor("/v1/messages", r)
		body := strings.Replace(claudeRequest, `"model":"claude-synthetic"`, `"model":"`+c.model+`"`, 1)
		f.serve(httptest.NewRecorder(), r, []byte(body), func(_ context.Context, in *apppb.BridgeTurn, _ func(*apppb.BridgeEvent) error) error {
			got = in.GetModel()
			return nil
		})
		if got != c.want {
			t.Errorf("%s with betas %q: model %q, want %q", c.model, c.betas, got, c.want)
		}
	}
}

func TestFrontCodeModeToolRoundTrip(t *testing.T) {
	body := `{"model":"synthetic","input":[
 {"type":"additional_tools","role":"developer","tools":[{"type":"namespace","name":"functions","tools":[{"type":"custom","name":"exec","description":"Run caller code"}]}]},
 {"type":"message","role":"user","content":[{"type":"input_text","text":"run it"}]},
 {"type":"custom_tool_call","call_id":"before","name":"exec","input":"text('before')"},
 {"type":"custom_tool_call_output","call_id":"before","output":"before"}]}`
	request := httptest.NewRequest("POST", "/v1/responses", nil)
	recorder := httptest.NewRecorder()
	openaiResponses(recorder, request, []byte(body), func(_ context.Context, turn *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error {
		if len(turn.Tools) != 1 || turn.Tools[0].Name != "exec" || turn.Tools[0].Schema != bridgewire.CustomSchema || len(turn.Items) != 3 || turn.Items[1].GetCall().GetName() != "exec" || turn.Items[2].GetResult().GetText() != "before" {
			t.Fatalf("code-mode turn: %v", turn)
		}
		if err := send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Call{Call: &apppb.BridgeToolCall{Id: "after", Name: "exec", Arguments: `{"input":"text('after')"}`}}}); err != nil {
			return err
		}
		return send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Stop{Stop: &apppb.BridgeStop{Reason: apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL}}})
	})
	var response struct {
		Output []struct{ Type, Name, Input string }
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil || len(response.Output) != 1 || response.Output[0].Type != "custom_tool_call" || response.Output[0].Name != "exec" || response.Output[0].Input != "text('after')" {
		t.Fatalf("code-mode answer: %s (%v)", recorder.Body, err)
	}
}
