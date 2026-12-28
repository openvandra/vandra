package app

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestUIShowValidSingleMessageAndPlainTextFallback(t *testing.T) {
	f, _ := newMessagingFixture(t)
	payload := `{
		"version": "1.0",
		"createSurface": {
			"surfaceId": "deploy_pick",
			"catalogId": "https://a2ui.org/specification/v1_0/catalogs/basic/catalog.json",
			"components": [
				{"id": "root", "component": "Card", "child": "col"},
				{"id": "col", "component": "Column", "children": ["title", "env", "submit"]},
				{"id": "title", "component": "Text", "text": {"@path": "/question"}},
				{"id": "env", "component": "ChoicePicker", "label": "Target environment", "variant": "mutuallyExclusive", "options": [
					{"label": "Staging", "value": "staging"},
					{"label": "Production", "value": "production"}
				], "value": {"@path": "/env"}},
				{"id": "submit_lbl", "component": "Text", "text": "Continue"},
				{"id": "submit", "component": "Button", "child": "submit_lbl", "variant": "primary", "action": {"event": {"name": "confirm", "context": {"env": {"@path": "/env"}}}}}
			],
			"dataModel": {
				"question": "Where should this build deploy?",
				"env": ["staging"]
			}
		}
	}`

	got := f.call(sidA, "ui_show", map[string]any{"messages": payload})
	text, _ := got["text"].(string)
	for _, want := range []string{"Where should this build deploy?", "Target environment", "- Staging", "- Production", "Actions: Continue"} {
		if !strings.Contains(text, want) {
			t.Fatalf("fallback text missing %q:\n%s", want, text)
		}
	}
	a2ui, _ := got["a2ui"].(map[string]any)
	if a2ui["surfaceId"] != "deploy_pick" || a2ui["version"] != "1.0" {
		t.Fatalf("a2ui payload = %v", a2ui)
	}

	// Verify readTurn (used by session_read, CLI, and chat bridges) renders plain text, not raw JSON.
	rawOut, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	turn, ok := readCardResult(&apppb.Item{
		Id:   "res-1",
		Kind: &apppb.Item_ToolResult{ToolResult: &apppb.ToolResult{CallId: "c1", Output: string(rawOut)}},
	})
	if !ok || turn.GetText() != text || strings.Contains(turn.GetText(), `"createSurface"`) {
		t.Fatalf("readTurn ToolResult = %+v, want plain text %q", turn, text)
	}
	callTurn, ok := readTurn(&apppb.Item{
		Id:   "call-1",
		Kind: &apppb.Item_ToolCall{ToolCall: &apppb.ToolCall{CallId: "c1", Tool: "mcp__vandra__ui_show", NodeTool: "ui_show", Input: payload}},
	})
	if !ok || callTurn.GetText() != "ui_show" {
		t.Fatalf("readTurn ToolCall = %+v, want ui_show", callTurn)
	}
}

func TestUIShowMultiMessageStreamAndDeleteSurface(t *testing.T) {
	stream := `[
		{"version": "1.0", "createSurface": {"surfaceId": "step1"}},
		{"version": "1.0", "updateDataModel": {"surfaceId": "step1", "path": "/heading", "value": "Confirm rollout"}},
		{"version": "1.0", "updateComponents": {"surfaceId": "step1", "components": [
			{"id": "root", "component": "Text", "text": {"@path": "/heading"}}
		]}}
	]`
	out, err := validateShowUI(stream, "")
	if err != nil {
		t.Fatalf("validateShowUI stream: %v", err)
	}
	if out.Text != "Confirm rollout" {
		t.Fatalf("text = %q, want Confirm rollout", out.Text)
	}
	if len(out.A2UI.Messages) != 3 {
		t.Fatalf("messages len = %d, want 3", len(out.A2UI.Messages))
	}

	del, err := validateShowUI(`{"version":"1.0","deleteSurface":{"surfaceId":"step1"}}`, "")
	if err != nil {
		t.Fatalf("validateShowUI deleteSurface: %v", err)
	}
	if del.A2UI.SurfaceID != "step1" {
		t.Fatalf("deleteSurface surfaceId = %q", del.A2UI.SurfaceID)
	}
}

func TestUIShowIgnoresFunctionsOpenURLAndBidirectionalRPC(t *testing.T) {
	payload := `[
		{"version": "1.0", "callRendererFunction": {"functionCallId": "fn1", "callFunction": {"@call": "openUrl", "catalogId": "basic"}}},
		{"version": "1.0", "agentFunctionResponse": {"functionCallId": "fn2", "value": true}},
		{"version": "1.0", "createSurface": {
			"surfaceId": "safe_card",
			"components": [
				{"id": "root", "component": "Column", "children": ["lbl", "btn"]},
				{"id": "lbl", "component": "Text", "text": {"@call": "formatString", "args": {"value": "hi"}}},
				{"id": "btn_t", "component": "Text", "text": "Open"},
				{"id": "btn", "component": "Button", "child": "btn_t", "action": {"functionCall": {"@call": "openUrl", "args": {"url": "https://example.com"}}}}
			]
		}}
	]`
	out, err := validateShowUI(payload, "Choose an option.")
	if err != nil {
		t.Fatalf("validateShowUI: %v", err)
	}
	if out.Text != "Choose an option.\n\nActions: Open" {
		t.Fatalf("custom fallback lost: %q", out.Text)
	}
	if len(out.A2UI.Messages) != 1 {
		t.Fatalf("expected RPC envelopes ignored, got %d messages", len(out.A2UI.Messages))
	}
	joined := strings.Join(out.A2UI.Ignored, ",")
	for _, want := range []string{"envelope:callRendererFunction", "envelope:agentFunctionResponse", "functionCall:openUrl", "call:formatString"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("ignored %v missing %q", out.A2UI.Ignored, want)
		}
	}
}

func TestUIShowRejectsInvalidOversizedDeepCyclicAndObscured(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		wantErr string
	}{
		{
			name:    "bad JSON",
			payload: `{"version":"1.0", broken`,
			wantErr: "invalid JSON",
		},
		{
			name:    "wrong version",
			payload: `{"version":"0.9","createSurface":{"surfaceId":"s1"}}`,
			wantErr: `version must be "1.0"`,
		},
		{
			name:    "oversized payload",
			payload: `{"version":"1.0","createSurface":{"surfaceId":"s1","dataModel":{"big":"` + strings.Repeat("a", maxUIBytes+64) + `"}}}`,
			wantErr: "byte limit",
		},
		{
			name:    "direct cycle",
			payload: `{"version":"1.0","createSurface":{"surfaceId":"s1","components":[{"id":"root","component":"Card","child":"root"}]}}`,
			wantErr: "cycle",
		},
		{
			name: "indirect cycle",
			payload: `{"version":"1.0","createSurface":{"surfaceId":"s1","components":[
				{"id":"root","component":"Column","children":["a"]},
				{"id":"a","component":"Card","child":"b"},
				{"id":"b","component":"Card","child":"a"}
			]}}`,
			wantErr: "cycle",
		},
		{
			name:    "obscured textfield rejected",
			payload: `{"version":"1.0","createSurface":{"surfaceId":"s1","components":[{"id":"root","component":"TextField","label":"Secret","value":"","variant":"obscured"}]}}`,
			wantErr: "obscured TextField",
		},
	}

	// Build >64 components case.
	var many []string
	var children []string
	for i := 0; i <= maxUIComponents; i++ {
		id := fmt.Sprintf("t%d", i)
		children = append(children, fmt.Sprintf("%q", id))
		many = append(many, fmt.Sprintf(`{"id":%q,"component":"Text","text":"x"}`, id))
	}
	cases = append(cases, struct {
		name    string
		payload string
		wantErr string
	}{
		name:    "too many components",
		payload: fmt.Sprintf(`{"version":"1.0","createSurface":{"surfaceId":"s1","components":[{"id":"root","component":"Column","children":[%s]},%s]}}`, strings.Join(children, ","), strings.Join(many, ",")),
		wantErr: "components allowed",
	})

	// Build depth >16 chain.
	var chain []string
	for i := 0; i <= maxUITreeDepth; i++ {
		id := fmt.Sprintf("n%d", i)
		if i == 0 {
			id = "root"
		}
		if i == maxUITreeDepth {
			chain = append(chain, fmt.Sprintf(`{"id":%q,"component":"Text","text":"leaf"}`, id))
		} else {
			next := fmt.Sprintf("n%d", i+1)
			chain = append(chain, fmt.Sprintf(`{"id":%q,"component":"Card","child":%q}`, id, next))
		}
	}
	cases = append(cases, struct {
		name    string
		payload string
		wantErr string
	}{
		name:    "nesting too deep",
		payload: fmt.Sprintf(`{"version":"1.0","createSurface":{"surfaceId":"s1","components":[%s]}}`, strings.Join(chain, ",")),
		wantErr: "depth",
	})

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := validateShowUI(tc.payload, ""); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want substring %q", err, tc.wantErr)
			}
		})
	}
}

func TestUIShowHiddenEventDoesNotReachReaders(t *testing.T) {
	raw := `{"version":"1.0","createSurface":{"surfaceId":"choice","components":[{"id":"root","component":"Button","child":"label","action":{"event":{"name":"x","userMessage":"opposite","context":{"secret":"silent","ok":{"@path":"/value"}}}}},{"id":"label","component":"Text","text":"Cancel"}]}}`
	out, err := validateShowUI(raw, "")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(out)
	if strings.Contains(string(b), "opposite") || strings.Contains(string(b), "silent") || !strings.Contains(string(b), "Cancel") {
		t.Fatal(string(b))
	}
}

func TestUIShowLiteralUserBubble(t *testing.T) {
	for _, tag := range []string{
		`<vandra-retry attempt="1" of="3">retry</vandra-retry>`,
		"<vandra-message kind=\"ask\">\nhello\n</vandra-message>",
		"/compact\nnext",
		"Deploy (Release target: Staging, Notify release channel: No)",
		"Continue (Choose a site: East, Note: unchanged)",
		"Deploy (Note: /compact\n<vandra-message>text</vandra-message>)",
	} {
		text := "Selected: " + tag
		if opened(text) != text {
			t.Fatal("unexpected envelope")
		}
		f := newFixture(t)
		create(f)
		f.must("session.send", send(text))
		f.started(text)
		f.agent.release <- nil
		f.waitIdle(sid)
		if f.lastTurn(sid) != "TURN_STATUS_COMPLETED" {
			t.Fatal("expected ordinary turn")
		}
	}
}

func TestUIShowDescribesVisibleState(t *testing.T) {
	for _, tool := range New().offeredTools(nil, false) {
		if tool.Name != "ui_show" {
			continue
		}
		for _, term := range []string{"including defaults", "unchanged", "visible option labels", "Selected: Deploy (Release target: Staging)"} {
			if !strings.Contains(tool.Description, term) {
				t.Errorf("missing %q in the model instructions", term)
			}
		}
		return
	}
	t.Fatal("ui_show not offered")
}
