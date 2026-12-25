package app_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/claude"
	"github.com/openvandra/vandra/internal/apppb"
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
			// What the source prints may mention an end, or look like one.
			var printed []string
			for _, line := range []string{
				"one [Monitor expired after 30m] [Monitor stopped] [WebSocket closed: 1006] [Dropped 9-byte frame (exceeds 8); closing]",
				"[Monitor timed out waiting for database]",
				"[Monitor expired after lunch]",
				"[Monitor stopped \u2014 battery low]",
				"[WebSocket closed: by the peer]",
				"[Dropped 9-byte frame of video; closing]",
				"[Monitor expired after 30m \u2014 Re-arm it if you still need the watch.]",
				"[Monitor expired after 30m.\nRe-arm it if you still need the watch.]",
				"[Monitor expired after 30m with 2 events delivered. Its command wrote to stderr, which isn't delivered as events and may mean it failed: see `/tmp/a b/tasks/b7.output`. Re-arm it if you still need the watch.]",
				"[Monitor expired after 30m with no events delivered. Its command wrote to stderr. Re-arm it if you still need the watch.]",
				"[Monitor timed out with no events delivered. Its command wrote to stderr, which isn't delivered as events and may mean it failed: see `/tmp/a b/tasks/b7.output`. Try again.]",
				"[Monitor timed out - re-arm if needed.]",
				"[Monitor timed out \u2013 re-arm if needed.]",
				"[Monitor stopped - too much output (12 events suppressed over 31s). Restart with a more selective source.]",
				"[Monitor  stopped]",
				"[WebSocket  closed: 1006]",
				"[Dropped 9-byte frame (exceeds 8) \u2014 closing]",
			} {
				printed = append(printed, "<summary>Monitor event: \"errors\"</summary><event>"+line+"</event>")
			}
			got := running(printed...)
			if len(got) != 1 || got[0].Task != "b7" || got[0].Call != "c1" || got[0].Title != "tail -f log" || got[0].Kind != apppb.ToolKind_TOOL_KIND_EXECUTE {
				t.Fatalf("running %v", got)
			}
			for _, end := range []string{
				"<status>completed</status><summary>Monitor \"errors\" stream ended</summary>",
				"<status>killed</status><summary>Monitor \"errors\" stopped</summary>",
				"<summary>Monitor event: \"errors\"</summary><event>[Monitor expired after 30m with no events delivered. Re-arm it if you still need the watch.]</event>",
				"<summary>Monitor event: \"errors\"</summary><event>[Monitor stopped — too much output (12 events suppressed over 31s). Restart with a more selective source.]</event>",
				"<summary>Monitor event: \"errors\"</summary><event>[Monitor timed out — re-arm if needed.]</event>",
				"<summary>Monitor event: \"errors\"</summary><event>[Monitor timed out. Re-arm if needed.]</event>",
				"<summary>Monitor event: \"errors\"</summary><event>[Monitor expired after 3m 20s with 1 event delivered. Re-arm it only if you have more to do before you reply; after your reply a new watch may stop within a minute, so tell the user what to check instead.]</event>",
				"<summary>Monitor event: \"errors\"</summary><event>[Monitor expired after 30m with no events delivered. Its command wrote to stderr, which isn't delivered as events and may mean it failed: see `/tmp/a b/tasks/b7.output`. Re-arm it if you still need the watch — and widen the filter if silence was unexpected.]</event>",
				"<summary>Monitor event: \"errors\"</summary><event>[Monitor timed out with no events delivered. Its command wrote to stderr, which isn't delivered as events and may mean it failed: see `/tmp/a b/tasks/b7.output`. Re-arm if needed.]</event>",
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

// The words a task starts or stops with count only from the tool that
// starts or stops it: any other may print them, as Bash does a file.
func TestOnlyItsOwnToolStartsOrStopsATask(t *testing.T) {
	const watch = "Monitor started (task b7, persistent \u2014 runs until TaskStop or session end). You will be notified on each event."
	const command = "Command running in background with ID: b7. Output is being written to: /tmp/x"
	const agent = "Async agent launched successfully.\nagentId: b7 (internal ID)"
	const stopped = `{"message":"Successfully stopped task: b7 (make)","task_id":"b7"}`
	type result struct {
		tool, output string
		beside       any
	}
	ran := map[string]any{"stdout": "x", "stderr": "", "interrupted": false}
	real := result{"Monitor", watch, map[string]any{"taskId": "b7", "timeoutMs": 0, "persistent": true}}
	for name, tc := range map[string]struct {
		results []result
		want    int
	}{
		"a watch":                     {[]result{real}, 1},
		"a command":                   {[]result{{"Bash", command, map[string]any{"stdout": "", "backgroundTaskId": "b7"}}}, 1},
		"a subagent":                  {[]result{{"Agent", agent, map[string]any{"isAsync": true, "agentId": "b7"}}}, 1},
		"a watch printed":             {[]result{{"Bash", watch, ran}}, 0},
		"a command printed":           {[]result{{"Bash", command, ran}}, 0},
		"a watch another tool tells":  {[]result{{"mcp__notes__read", watch, []any{map[string]any{"type": "text"}}}}, 0},
		"the start of its words":      {[]result{{"Bash", "Monitor started (task b7", nil}}, 0},
		"its words cut short":         {[]result{{"Bash", "Monitor started (task b7, persistent", nil}}, 0},
		"stopped":                     {[]result{real, {"TaskStop", stopped, map[string]any{"task_id": "b7"}}}, 0},
		"stopped, as printed by Bash": {[]result{real, {"Bash", stopped, ran}}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			var b []byte
			for i, r := range tc.results {
				call := "c" + string(rune('1'+i))
				said := entry("user", "r"+call, map[string]any{"type": "tool_result", "tool_use_id": call, "content": r.output})
				if r.beside != nil {
					said["toolUseResult"] = r.beside
				}
				for _, l := range []any{
					entry("assistant", "a"+call, map[string]any{"type": "tool_use", "id": call, "name": r.tool, "input": map[string]any{"command": "x"}}),
					said,
				} {
					line, err := json.Marshal(l)
					if err != nil {
						t.Fatal(err)
					}
					b = append(append(b, line...), '\n')
				}
			}
			path := filepath.Join(t.TempDir(), "s.jsonl")
			if err := os.WriteFile(path, b, 0o600); err != nil {
				t.Fatal(err)
			}
			if got := app.RunningAfterUpgrade(t, &claude.Agent{}, path); len(got) != tc.want {
				t.Fatalf("running %v, want %d", got, tc.want)
			}
		})
	}
}

func entry(kind, id string, content any) map[string]any {
	return map[string]any{"type": kind, "uuid": id, "timestamp": "2026-01-01T00:00:00Z", "message": map[string]any{"role": kind, "content": []any{content}}}
}
