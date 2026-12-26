package claude

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestEngineSendsMidTurnUserSteeringOutsideToolResult(t *testing.T) {
	a := newEngine(t)
	tool := &apppb.BridgeTool{Name: "echo", Schema: `{"type":"object"}`}

	first := serve(t, a, &apppb.BridgeTurn{
		Tools: []*apppb.BridgeTool{tool},
		Items: []*apppb.BridgeItem{{Kind: &apppb.BridgeItem_User{User: "please use the tool"}}},
	})
	if first.err != nil || len(first.calls) != 1 || first.stop != apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL {
		t.Fatalf("first turn = %+v", first)
	}
	call := first.calls[0]

	second := serve(t, a, &apppb.BridgeTurn{
		Tools: []*apppb.BridgeTool{tool},
		Items: []*apppb.BridgeItem{
			{Kind: &apppb.BridgeItem_User{User: "please use the tool"}},
			{Kind: &apppb.BridgeItem_Assistant{Assistant: first.text}},
			{Kind: &apppb.BridgeItem_Call{Call: call}},
			{Kind: &apppb.BridgeItem_Result{Result: &apppb.BridgeToolResult{CallId: call.GetId(), Text: "tool output only"}}},
			{Kind: &apppb.BridgeItem_User{User: "real human steer"}},
		},
	})
	if second.err != nil {
		t.Fatalf("second turn err: %+v", second.err)
	}
	// The tool result itself must contain only "tool output only", while the
	// user's steering message must arrive separately via the user frame before
	// the MCP response.
	want := "got tool output only | steer: real human steer"
	if second.text != want {
		t.Fatalf("second turn text = %q, want %q", second.text, want)
	}
}

func TestEngineFoldsSystemRemindersBesideToolResultWithoutFoldingSteering(t *testing.T) {
	tool := &apppb.BridgeTool{Name: "echo", Schema: `{"type":"object"}`}

	for _, tc := range []struct {
		name   string
		beside []*apppb.BridgeItem
		want   string
	}{
		{
			name:   "reminder_only",
			beside: []*apppb.BridgeItem{{Kind: &apppb.BridgeItem_User{User: "<system-reminder>result reminder</system-reminder>"}}},
			want:   "got tool output only\n\n<system-reminder>result reminder</system-reminder>",
		},
		{
			name: "reminder_and_human_steer",
			beside: []*apppb.BridgeItem{
				{Kind: &apppb.BridgeItem_User{User: "<system-reminder>file changed</system-reminder>"}},
				{Kind: &apppb.BridgeItem_User{User: "real human steer"}},
			},
			want: "got tool output only\n\n<system-reminder>file changed</system-reminder> | steer: real human steer",
		},
		{
			name: "text_between_reminders_is_steering",
			beside: []*apppb.BridgeItem{
				{Kind: &apppb.BridgeItem_User{User: "<system-reminder>a</system-reminder>\nreal human steer\n<system-reminder>b</system-reminder>"}},
			},
			want: "got tool output only | steer: <system-reminder>a</system-reminder>\nreal human steer\n<system-reminder>b</system-reminder>",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newEngine(t)
			first := serve(t, a, &apppb.BridgeTurn{
				Tools: []*apppb.BridgeTool{tool},
				Items: []*apppb.BridgeItem{{Kind: &apppb.BridgeItem_User{User: "please use the tool"}}},
			})
			if first.err != nil || len(first.calls) != 1 || first.stop != apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL {
				t.Fatalf("first turn = %+v", first)
			}
			call := first.calls[0]
			items := []*apppb.BridgeItem{
				{Kind: &apppb.BridgeItem_User{User: "please use the tool"}},
				{Kind: &apppb.BridgeItem_Assistant{Assistant: first.text}},
				{Kind: &apppb.BridgeItem_Call{Call: call}},
				{Kind: &apppb.BridgeItem_Result{Result: &apppb.BridgeToolResult{CallId: call.GetId(), Text: "tool output only"}}},
			}
			items = append(items, tc.beside...)
			second := serve(t, a, &apppb.BridgeTurn{Tools: []*apppb.BridgeTool{tool}, Items: items})
			if second.err != nil {
				t.Fatalf("second turn err: %+v", second.err)
			}
			if second.text != tc.want {
				t.Fatalf("second turn text = %q, want %q", second.text, tc.want)
			}
		})
	}
}

func TestTranscriptKeepsUserSteeringOutsideToolResult(t *testing.T) {
	raw := transcript(transcriptOf{
		session: "sess-steer",
		work:    "/tmp/synthetic-work",
		name:    func(s string) string { return "mcp__vandra__" + s },
		model:   "claude-synthetic",
		day:     "2026-01-01",
		history: []*apppb.BridgeItem{
			{Kind: &apppb.BridgeItem_User{User: "start"}},
			{Kind: &apppb.BridgeItem_Call{Call: &apppb.BridgeToolCall{Id: "call_1", Name: "Bash", Arguments: `{"cmd":"ls"}`}}},
			{Kind: &apppb.BridgeItem_Result{Result: &apppb.BridgeToolResult{CallId: "call_1", Text: "stdout only"}}},
			{Kind: &apppb.BridgeItem_User{User: "<system-reminder>file changed</system-reminder>"}},
			{Kind: &apppb.BridgeItem_User{User: "human steer text"}},
			{Kind: &apppb.BridgeItem_Image{Image: &apppb.BridgeImage{MediaType: "image/png", Data: []byte("png")}}},
			{Kind: &apppb.BridgeItem_Assistant{Assistant: "acknowledged"}},
		},
	})

	type entry struct {
		Type       string `json:"type"`
		UUID       string `json:"uuid"`
		ParentUUID string `json:"parentUuid"`
		Message    struct {
			Role    string `json:"role"`
			Content []struct {
				Type      string `json:"type"`
				ToolUseID string `json:"tool_use_id"`
				Text      string `json:"text"`
				Content   []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"content"`
		} `json:"message"`
		Attachment struct {
			Type        string `json:"type"`
			CommandMode string `json:"commandMode"`
			HumanTurn   bool   `json:"humanTurn"`
			Origin      struct {
				Kind string `json:"kind"`
			} `json:"origin"`
			Prompt []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"prompt"`
		} `json:"attachment"`
	}

	var entries []entry
	for _, line := range bytes.Split(bytes.TrimSpace(raw), []byte{'\n'}) {
		var e entry
		if err := json.Unmarshal(line, &e); err != nil {
			t.Fatal(err)
		}
		entries = append(entries, e)
	}

	toolIdx := -1
	for i, e := range entries {
		if e.Type == "user" && len(e.Message.Content) != 0 && e.Message.Content[0].Type == "tool_result" {
			toolIdx = i
			break
		}
	}
	if toolIdx < 0 {
		t.Fatalf("no tool_result user entry found in transcript:\n%s", raw)
	}
	toolEntry := entries[toolIdx]
	if len(toolEntry.Message.Content) != 1 {
		t.Fatalf("tool_result entry blocks = %d, want 1", len(toolEntry.Message.Content))
	}
	res := toolEntry.Message.Content[0]
	if res.ToolUseID != "call_1" || len(res.Content) != 1 || res.Content[0].Text != "stdout only\n\n<system-reminder>file changed</system-reminder>" {
		t.Fatalf("tool_result = %+v", res)
	}
	if strings.Contains(res.Content[0].Text, "human steer") {
		t.Fatalf("steer leaked into tool_result: %q", res.Content[0].Text)
	}
	if toolIdx+1 >= len(entries) {
		t.Fatalf("missing queued_command attachment after tool_result:\n%s", raw)
	}
	attEntry := entries[toolIdx+1]
	if attEntry.Type != "attachment" || attEntry.ParentUUID != toolEntry.UUID {
		t.Fatalf("entry after tool_result = type:%q parent:%q, want attachment with parent %q", attEntry.Type, attEntry.ParentUUID, toolEntry.UUID)
	}
	att := attEntry.Attachment
	if att.Type != "queued_command" || att.CommandMode != "prompt" || att.Origin.Kind != "human" || !att.HumanTurn {
		t.Fatalf("queued_command attachment = %+v", att)
	}
	if len(att.Prompt) != 2 || att.Prompt[0].Type != "text" || att.Prompt[0].Text != "human steer text" || att.Prompt[1].Type != "image" {
		t.Fatalf("queued_command prompt = %+v, want [text, image]", att.Prompt)
	}
}
