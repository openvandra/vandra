package codex

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// BenchmarkProject measures projecting a rollout whose records are mixed
// the way long threads' are: items, the model-level records beside them,
// token counts and streamed output, of which only items are shown.
func BenchmarkProject(b *testing.B) {
	big := func(n int) string { return strings.Repeat("x", n) }
	var lines [][]byte
	size := 0
	for i := range 60 {
		id := fmt.Sprintf("call_%d", i)
		var v any
		switch i % 6 {
		case 0:
			v = map[string]any{"type": "response_item", "payload": map[string]any{"type": "function_call_output", "call_id": id, "output": big(10000)}}
		case 1:
			v = map[string]any{"type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": map[string]any{"type": "AgentMessage", "id": "m" + id, "content": []any{map[string]any{"type": "Text", "text": big(1000)}}}}}
		case 2:
			v = map[string]any{"type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": map[string]any{"type": "CommandExecution", "id": id, "command": []string{"bash", "-lc", "ls"}, "parsed_cmd": []any{}, "status": "completed", "aggregated_output": big(20000)}}}
		case 3:
			v = map[string]any{"type": "event_msg", "payload": map[string]any{"type": "token_count", "info": map[string]any{"total": big(300)}}}
		case 4:
			v = map[string]any{"type": "turn_context", "payload": map[string]any{"cwd": "/w", "x": big(5000)}}
		case 5:
			v = map[string]any{"type": "event_msg", "payload": map[string]any{"type": "exec_command_output_delta", "chunk": big(200)}}
		}
		line, _ := json.Marshal(v)
		lines = append(lines, line)
		size += len(line) + 1
	}
	a := &Agent{}
	b.SetBytes(int64(size))
	for b.Loop() {
		for _, l := range lines {
			_, _ = a.Project(l)
		}
	}
}
