package claude

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/Bowl42/vandra/internal/apppb"
)

func TestNativeTailCoverage(t *testing.T) {
	of := transcriptOf{session: "synthetic-session", work: "/synthetic/work", model: "synthetic-model", name: engineToolName, history: []*apppb.BridgeItem{
		user("question"), assistant("calling"), call(&apppb.BridgeToolCall{Id: "toolu_synthetic", Name: "echo", Arguments: `{"say":"hi","n":9007199254740993}`}), result("toolu_synthetic", "answer"),
	}}
	full := transcript(of)
	entries, ok := nativeMessages(full)
	if !ok || len(entries) != 3 {
		t.Fatal("synthetic messages")
	}
	for _, coverage := range []string{"user", "assistant_text", "assistant_call", "wrong_text", "wrong_call_id", "wrong_arguments"} {
		t.Run(coverage, func(t *testing.T) {
			entries, _ := nativeMessages(full)
			var native []byte
			for i, entry := range entries[:2] {
				if i == 1 {
					switch coverage {
					case "user":
						continue
					case "assistant_text":
						entry.message["content"] = entry.blocks[:1]
					case "wrong_text":
						entry.message["content"] = []any{map[string]any{"type": "text", "text": "different"}}
					case "wrong_arguments":
						entry.message["content"] = []any{entry.blocks[0], map[string]any{"type": "tool_use", "id": "toolu_synthetic", "name": "echo", "input": map[string]any{"say": "hi", "n": json.Number("9007199254740992")}}}
					case "wrong_call_id":
						entry.message["content"] = []any{entry.blocks[0], map[string]any{"type": "tool_use", "id": "another", "name": "echo", "input": map[string]any{"say": "hi"}}}
					}
				}
				line, _ := json.Marshal(entry.fields)
				native = append(append(native, line...), '\n')
			}
			data, ok := nativeTail(native, of)
			if coverage == "wrong_text" || coverage == "wrong_call_id" || coverage == "wrong_arguments" {
				if ok {
					t.Fatal("ambiguous coverage accepted")
				}
				return
			}
			if !ok || !bytes.HasPrefix(data, native) {
				t.Fatal("native prefix lost")
			}
			// Running coverage again proves every appended block matches the intended
			// history, including the call id and the tool result, without duplication.
			again, ok := nativeTail(data, of)
			if !ok || !bytes.Equal(data, again) {
				t.Fatal("tail missing or duplicated")
			}
		})
	}
}
