package app_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/claude"
	"github.com/openvandra/vandra/internal/app/codex"
	"github.com/openvandra/vandra/internal/app/pi"
)

// The digest of the fixtures below under app.TranscriptFormat. Changing
// one without the other fails the test.
const (
	goldenFormat = 7
	goldenDigest = `claude e8aca9e51986ef20aedb5fafba4a7af94036f7455f73bf5b18636f4af70d0157
codex 65d513c570538e3379b1e7704ebc3ce627bc385804df9f4a08118b77b979a315
pi 06a37f38e461defe39f87becff4660568b3cc25731744b8f3361a45e90ed0f66
`
)

// Synthetic lines in the shapes each shipped agent writes, %[1]d standing
// for the round they are repeated in, so the index sets marks.
var formatFixtures = []struct {
	name  string
	agent app.Agent
	lines []string
}{
	{"claude", &claude.Agent{}, []string{
		`{"type":"custom-title","customTitle":"Fix login %[1]d"}`,
		`{"type":"user","uuid":"u%[1]d","timestamp":"2026-01-01T00:00:00Z","message":{"role":"user","content":"hello %[1]d"}}`,
		`{"type":"assistant","uuid":"a%[1]d","timestamp":"2026-01-01T00:00:01Z","requestId":"req_%[1]d","message":{"id":"msg_%[1]d","model":"claude-x","content":[{"type":"thinking","thinking":"hm","signature":"s"},{"type":"text","text":"x"},` +
			`{"type":"tool_use","id":"toolu_%[1]d","name":"Bash","input":{"command":"make","run_in_background":true}}],` +
			`"usage":{"input_tokens":2,"cache_creation_input_tokens":30,"cache_read_input_tokens":400,"output_tokens":5}}}`,
		`{"type":"user","uuid":"r%[1]d","message":{"content":[{"type":"tool_result","tool_use_id":"toolu_%[1]d","content":"Command running in background with ID: bx%[1]d. Output is being written to: /tmp/x"}]}}`,
		`{"type":"user","uuid":"t%[1]d","origin":{"kind":"task-notification"},"message":{"content":"<task-notification><task-id>bx%[1]d</task-id><status>completed</status><summary>Built</summary></task-notification>"}}`,
	}},
	{"codex", &codex.Agent{}, []string{
		`{"timestamp":"2026-01-01T00:00:00Z","type":"session_meta","payload":{"id":"th","cwd":"/w","model_provider":"openai"}}`,
		`{"timestamp":"2026-01-01T00:00:01Z","type":"turn_context","payload":{"turn_id":"t%[1]d","cwd":"/w","model":"gpt-x"}}`,
		`{"timestamp":"2026-01-01T00:00:02Z","type":"event_msg","payload":{"type":"item_completed","thread_id":"th","turn_id":"t%[1]d","item":{"type":"UserMessage","id":"u%[1]d","content":[{"type":"text","text":"list files","text_elements":[]}]}}}`,
		`{"timestamp":"2026-01-01T00:00:03Z","type":"event_msg","payload":{"type":"item_completed","thread_id":"th","turn_id":"t%[1]d","item":{"type":"CommandExecution","id":"call_%[1]d","process_id":"1","command":["/bin/bash","-lc","ls"],"cwd":"file:///w","status":"completed","aggregated_output":"a\n","exit_code":0}}}`,
		`{"timestamp":"2026-01-01T00:00:04Z","type":"event_msg","payload":{"type":"item_completed","thread_id":"th","turn_id":"t%[1]d","item":{"type":"AgentMessage","id":"msg_%[1]d","content":[{"type":"Text","text":"One file."}]}}}`,
		`{"timestamp":"2026-01-01T00:00:05Z","type":"token_usage_record","payload":{"turn_id":"t%[1]d","response_id":"resp_%[1]d","usage":{"input_tokens":1000,"cached_input_tokens":600,"output_tokens":50}}}`,
		`{"timestamp":"2026-01-01T00:00:06Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":1000,"cached_input_tokens":600,"output_tokens":50},"model_context_window":258400}}}`,
	}},
	{"pi", &pi.Agent{}, []string{
		`{"type":"session_info","name":"Fix login %[1]d"}`,
		`{"type":"session","version":3,"id":"s1","timestamp":"2026-01-01T00:00:00Z","cwd":"/p"}`,
		`{"type":"message","id":"u%[1]d","parentId":null,"timestamp":"2026-01-01T00:00:01Z","message":{"role":"user","content":"one","timestamp":1}}`,
		`{"type":"message","id":"a%[1]d","parentId":"u%[1]d","timestamp":"2026-01-01T00:00:02Z","message":{"role":"assistant",` +
			`"content":[{"type":"thinking","thinking":"Look first."},{"type":"text","text":"Let me check."},{"type":"toolCall","id":"call_%[1]d","name":"bash","arguments":{"command":"ls"}}],` +
			`"provider":"anthropic","model":"claude-x","usage":{"input":10,"output":3,"cacheRead":0,"cacheWrite":0},"stopReason":"toolUse","timestamp":2}}`,
	}},
}

// What a transcript's index keeps, and the items it counts, are those
// app.TranscriptFormat stands for: an index kept by an earlier build is
// taken up only while they are. Changing them changes the format.
func TestTranscriptFormat(t *testing.T) {
	dir := t.TempDir()
	var digests strings.Builder
	for _, f := range formatFixtures {
		var b strings.Builder
		for round := range 40 {
			for _, l := range f.lines {
				fmt.Fprintf(&b, l+"\n", round)
			}
		}
		path := filepath.Join(dir, f.name+".jsonl")
		if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&digests, "%s %s\n", f.name, app.TranscriptDigest(t, f.agent, path))
	}
	if app.TranscriptFormat != goldenFormat || digests.String() != goldenDigest {
		t.Fatalf("what a transcript's index keeps, or the items lines project to, changed (format %d, recorded %d).\n"+
			"Indexes kept under the old format would be taken up wrongly: bump app.TranscriptFormat, "+
			"then record it as goldenFormat and the digest as goldenDigest:\n%s", app.TranscriptFormat, goldenFormat, digests.String())
	}
}
