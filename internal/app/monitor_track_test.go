package app_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/claude"
	"github.com/Bowl42/vandra/internal/apppb"
)

// Each way Claude Code (2.1.318 to 2.1.355) says a call left something
// running is known as that call's task, though it was running before the
// index was upgraded, until news of its end.
func TestClaudeTasksRunFromTheirStartToTheirEnd(t *testing.T) {
	const told = ". You will be notified on each event. Keep working \u2014 do not poll or sleep."
	for name, tc := range map[string]struct{ tool, started string }{
		"expiring":     {"Monitor", "Monitor started (task b7, expires in 3m 20s unless the source ends first; you get one notice at expiry \u2014 re-arm if you still need the watch)" + told},
		"persistent":   {"Monitor", "Monitor started (task b7, persistent \u2014 runs until TaskStop or session end)" + told},
		"with timeout": {"Monitor", "Monitor started (task b7, timeout 300000ms)" + told},
		"background":   {"Bash", "Command running in background with ID: b7. Output is being written to: /tmp/x"},
		"timed out":    {"Bash", "Command did not complete within its 120s timeout and was moved to the background (ID: b7). Output is being written to: /tmp/x"},
		"message came": {"Bash", "Command was moved to the background (ID: b7) so that a message that arrived while it was running can reach you; it was not interrupted."},
		"by the user":  {"Bash", "Command was manually backgrounded by user with ID: b7. Output is being written to: /tmp/x"},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "s.jsonl")
			running := func(ends ...string) []*apppb.BackgroundTask {
				lines := []any{
					entry("assistant", "a", map[string]any{"type": "tool_use", "id": "c1", "name": tc.tool, "input": map[string]any{"command": "tail -f log", "description": "errors"}}),
					entry("user", "r", map[string]any{"type": "tool_result", "tool_use_id": "c1", "content": tc.started}),
				}
				for _, end := range ends {
					e := entry("user", "n", map[string]any{"type": "text", "text": "<task-notification><task-id>b7</task-id>" + end + "</task-notification>"})
					e["origin"] = map[string]any{"kind": "task-notification"}
					lines = append(lines, e)
				}
				var b []byte
				for _, l := range lines {
					line, err := json.Marshal(l)
					if err != nil {
						t.Fatal(err)
					}
					b = append(append(b, line...), '\n')
				}
				if err := os.WriteFile(path, b, 0o600); err != nil {
					t.Fatal(err)
				}
				return app.RunningAfterUpgrade(t, &claude.Agent{}, path)
			}
			// What the source prints may mention an end.
			got := running("<summary>Monitor event: \"errors\"</summary><event>one [Monitor expired after 30m] [Monitor stopped] [WebSocket closed: 1006] [Dropped 9-byte frame (exceeds 8); closing]</event>")
			if len(got) != 1 || got[0].Task != "b7" || got[0].Call != "c1" || got[0].Title != "tail -f log" || got[0].Kind != apppb.ToolKind_TOOL_KIND_EXECUTE {
				t.Fatalf("running %v", got)
			}
			for _, end := range []string{
				"<status>completed</status><summary>Monitor \"errors\" stream ended</summary>",
				"<status>killed</status><summary>Monitor \"errors\" stopped</summary>",
				"<summary>Monitor event: \"errors\"</summary><event>[Monitor expired after 30m with no events delivered. Re-arm it if you still need the watch.]</event>",
				"<summary>Monitor event: \"errors\"</summary><event>[Monitor stopped — too much output (12 events suppressed over 31s). Restart with a more selective source.]</event>",
				"<summary>Monitor event: \"errors\"</summary><event>[Monitor timed out — re-arm if needed.]</event>",
				"<summary>Monitor event: \"errors\"</summary><event>[Monitor stopped]</event>",
				"<summary>Monitor event: \"errors\"</summary><event>[WebSocket closed: 1006]</event>",
				"<summary>Monitor event: \"errors\"</summary><event>[Dropped 70000-byte frame (exceeds 65536); closing]</event>",
			} {
				if got := running(end); len(got) != 0 {
					t.Fatalf("running %v after %s", got, end)
				}
			}
		})
	}
}

func entry(kind, id string, content any) map[string]any {
	return map[string]any{"type": kind, "uuid": id, "timestamp": "2026-01-01T00:00:00Z", "message": map[string]any{"role": kind, "content": []any{content}}}
}
