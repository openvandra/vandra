package claude

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

const (
	sessionA = "11111111-1111-4111-8111-111111111111"
	sessionB = "22222222-2222-4222-8222-222222222222"
)

func TestLedgerListsSessionsAndTheirSubagents(t *testing.T) {
	root := t.TempDir()
	for _, p := range []string{
		"-w/" + sessionA + ".jsonl",
		"-w/" + sessionA + "/subagents/agent-1.jsonl",
		"-w/" + sessionA + "/subagents/workflows/wf_1/agent-2.jsonl",
		"-w/" + sessionA + "/subagents/workflows/wf_1/journal.jsonl",
		"-v/" + sessionB + ".jsonl",
		"-v/notes.jsonl",
		"-v/not-a-session/subagents/agent-2.jsonl",
	} {
		path := filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	files, err := (&Agent{Projects: root}).Ledger(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range files {
		rel, _ := filepath.Rel(root, f.Path)
		got = append(got, filepath.ToSlash(rel)+"|"+f.Native+"|"+map[bool]string{true: "main", false: "sub"}[f.Main])
	}
	slices.Sort(got)
	want := []string{
		"-v/" + sessionB + ".jsonl|" + sessionB + "|main",
		"-w/" + sessionA + ".jsonl|" + sessionA + "|main",
		"-w/" + sessionA + "/subagents/agent-1.jsonl|" + sessionA + "|sub",
		"-w/" + sessionA + "/subagents/workflows/wf_1/agent-2.jsonl|" + sessionA + "|sub",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q", got)
	}
	if files, err := (&Agent{Projects: filepath.Join(root, "none")}).Ledger(context.Background()); err != nil || files != nil {
		t.Fatalf("no projects: %v, %v", files, err)
	}
}

func TestMeterReadsEachMessagesUsage(t *testing.T) {
	at := "2026-01-02T03:04:05.678Z"
	when, _ := time.Parse(time.RFC3339, at)
	for _, c := range []struct {
		line string
		want []app.Usage
	}{
		{`{"type":"assistant","timestamp":"` + at + `","cwd":"/w","requestId":"req_1","message":{"id":"msg_1","model":"claude-x","usage":` +
			`{"input_tokens":2,"cache_creation_input_tokens":30,"cache_read_input_tokens":400,"output_tokens":5,` +
			`"cache_creation":{"ephemeral_5m_input_tokens":10,"ephemeral_1h_input_tokens":20},"speed":"standard"}}}`,
			[]app.Usage{{ID: "msg_1", At: when, Provider: "anthropic", Model: "claude-x", Cwd: "/w",
				Tokens: app.Tokens{Input: 2, CacheRead: 400, CacheWrite: 10, CacheWriteHour: 20, Output: 5}}}},
		// Without the split, every cache write is taken for five minutes; a
		// message without its own id is named by its request.
		{`{"type":"assistant","timestamp":"` + at + `","requestId":"req_2","isSidechain":true,"message":{"model":"claude-x","usage":` +
			`{"input_tokens":1,"cache_creation_input_tokens":7,"output_tokens":1,"speed":"fast"}}}`,
			[]app.Usage{{ID: "req_2", At: when, Provider: "anthropic", Model: "claude-x",
				Tokens: app.Tokens{Input: 1, CacheWrite: 7, Output: 1}, Unpriced: true, Subagent: true}}},
		// A split that does not add up says no lifetime, rather than one
		// taken for it.
		{`{"type":"assistant","timestamp":"` + at + `","message":{"id":"msg_3","model":"claude-x","usage":` +
			`{"input_tokens":1,"cache_creation_input_tokens":30,"output_tokens":1,` +
			`"cache_creation":{"ephemeral_5m_input_tokens":10,"ephemeral_1h_input_tokens":10}}}}`,
			[]app.Usage{{ID: "msg_3", At: when, Provider: "anthropic", Model: "claude-x",
				Tokens: app.Tokens{Input: 1, CacheWriteUnstated: 30, Output: 1}}}},
		{`{"type":"assistant","message":{"id":"m","model":"<synthetic>","usage":{"input_tokens":0}}}`, nil},
		{`{"type":"user","message":{"content":"what is \"usage\" of an \"assistant\"?"}}`, nil},
		{`{"type":"assistant","message":{"id":"m","model":"claude-x"}}`, nil},
		{`not json "usage" "assistant"`, nil},
	} {
		got := (&Agent{}).Meter().Line([]byte(c.line))
		if !slices.Equal(got, c.want) {
			t.Errorf("%s:\n got %+v\nwant %+v", c.line, got, c.want)
		}
	}
}

func TestMeterInvalidatesContextOnAutomaticCompaction(t *testing.T) {
	for _, line := range []string{
		`{"type":"system","subtype":"compact_boundary","timestamp":"2026-11-07T12:08:01Z"}`,
		`{"type":"user","isCompactSummary":true,"timestamp":"2026-11-07T12:08:02Z","message":{"role":"user","content":"summary"}}`,
	} {
		got := meter{}.Line([]byte(line))
		if len(got) != 1 || !got[0].Compacted || got[0].At.IsZero() {
			t.Fatalf("boundary: %v", got)
		}
	}
}
