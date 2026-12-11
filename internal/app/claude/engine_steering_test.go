package claude

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Bowl42/vandra/internal/apppb"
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
			{Kind: &apppb.BridgeItem_User{User: "human steer text"}},
			{Kind: &apppb.BridgeItem_Image{Image: &apppb.BridgeImage{MediaType: "image/png", Data: []byte("png")}}},
			{Kind: &apppb.BridgeItem_Assistant{Assistant: "acknowledged"}},
		},
	})

	var found bool
	for _, line := range bytes.Split(bytes.TrimSpace(raw), []byte{'\n'}) {
		var entry struct {
			Type    string `json:"type"`
			Message struct {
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
		}
		if err := json.Unmarshal(line, &entry); err != nil {
			t.Fatal(err)
		}
		if entry.Type != "user" || len(entry.Message.Content) == 0 || entry.Message.Content[0].Type != "tool_result" {
			continue
		}
		found = true
		c := entry.Message.Content
		if len(c) != 3 {
			t.Fatalf("user content blocks = %d, want 3 ([tool_result, text, image]): %s", len(c), line)
		}
		if c[0].ToolUseID != "call_1" || len(c[0].Content) != 1 || c[0].Content[0].Text != "stdout only" {
			t.Fatalf("tool_result contaminated: %+v", c[0])
		}
		if strings.Contains(c[0].Content[0].Text, "human steer") {
			t.Fatalf("steer leaked into tool_result: %q", c[0].Content[0].Text)
		}
		if c[1].Type != "text" || c[1].Text != "human steer text" {
			t.Fatalf("sibling text block = %+v", c[1])
		}
		if c[2].Type != "image" {
			t.Fatalf("sibling image block = %+v", c[2])
		}
	}
	if !found {
		t.Fatalf("no tool_result user entry found in transcript:\n%s", raw)
	}
}
