package claude

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// mixedLines are a transcript whose lines are mixed the way long sessions'
// are: replies, tool calls, large tool results and Claude Code's own bulky
// records, which have no items; and their size.
func mixedLines() ([][]byte, int) {
	big := func(n int) string { return strings.Repeat("x", n) }
	usage := map[string]any{"input_tokens": 2, "cache_creation_input_tokens": 500, "cache_read_input_tokens": 40000, "output_tokens": 300}
	var lines [][]byte
	size := 0
	for i := range 50 {
		id := fmt.Sprintf("%08d-0000-0000-0000-000000000000", i)
		var v any
		switch i % 5 {
		case 0:
			v = map[string]any{"type": "assistant", "uuid": id, "message": map[string]any{"id": "m" + id, "model": "claude-x", "usage": usage, "content": []any{map[string]any{"type": "text", "text": big(1000)}}}}
		case 1:
			v = map[string]any{"type": "assistant", "uuid": id, "message": map[string]any{"id": "m" + id, "model": "claude-x", "usage": usage, "content": []any{map[string]any{"type": "tool_use", "id": "t" + id, "name": "Bash", "input": map[string]any{"command": big(2000)}}}}}
		case 2:
			v = map[string]any{"type": "user", "uuid": id, "message": map[string]any{"content": []any{map[string]any{"type": "tool_result", "tool_use_id": "t" + id, "content": big(20000)}}}}
		case 3:
			v = map[string]any{"type": "attachment", "uuid": id, "attachment": map[string]any{"type": "x", "content": big(10000)}}
		case 4:
			v = map[string]any{"type": "api-request-blob", "message": map[string]any{"role": "user", "content": big(30000)}}
		}
		line, _ := json.Marshal(v)
		lines = append(lines, line)
		size += len(line) + 1
	}
	return lines, size
}

// BenchmarkProject measures projecting a long session's transcript.
func BenchmarkProject(b *testing.B) {
	lines, size := mixedLines()
	a := &Agent{}
	b.SetBytes(int64(size))
	for b.Loop() {
		for _, l := range lines {
			_, _ = a.Project(l)
		}
	}
}

// BenchmarkMeter measures reading the usage of a long session's
// transcript, which the Node does for every transcript.
func BenchmarkMeter(b *testing.B) {
	lines, size := mixedLines()
	m := (&Agent{}).Meter()
	b.SetBytes(int64(size))
	for b.Loop() {
		for _, l := range lines {
			_ = m.Line(l)
		}
	}
}

// BenchmarkProjectImage measures projecting a tool result holding a 10 MiB
// image, which is done again each time a client reads the image.
func BenchmarkProjectImage(b *testing.B) {
	data := base64.StdEncoding.EncodeToString(make([]byte, 10<<20))
	line, err := json.Marshal(map[string]any{"type": "user", "uuid": "u", "message": map[string]any{"content": []any{
		map[string]any{"type": "tool_result", "tool_use_id": "t", "content": []any{
			map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": data}},
		}},
	}}})
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(line)))
	for b.Loop() {
		items, err := (&Agent{}).Project(line)
		if err != nil || len(items[0].GetToolResult().GetImages()[0].GetData()) != 10<<20 {
			b.Fatal("image not projected", err)
		}
	}
}
