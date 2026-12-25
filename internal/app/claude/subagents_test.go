package claude

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestSubagentIsFoundByTheCallThatStartedIt(t *testing.T) {
	a := &Agent{Projects: t.TempDir()}
	s := app.SessionRef{ID: "s", Native: "01234567-89ab-cdef-0123-456789abcdef", Cwd: "/w"}
	dir := strings.TrimSuffix(a.TranscriptPath(s), ".jsonl") + "/subagents"
	write := func(rel, data string) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	line := func(uuid, kind, content string) string {
		return `{"uuid":"` + uuid + `","isSidechain":true,"type":"` + kind + `","message":{"role":"` + kind + `","content":` + content + `}}` + "\n"
	}
	write("agent-a1.meta.json", `{"toolUseId":"toolu_1"}`)
	write("agent-a1.jsonl", line("u1", "user", `"look around"`)+`{"uuid":"main","type":"user","message":{"content":"not its"}}`+"\n"+
		line("a1", "assistant", `[{"type":"text","text":"found it"}]`))
	write("nested/agent-a2.meta.json", `{"toolUseId":"toolu_2"}`)
	write("nested/agent-a2.jsonl", line("u2", "user", `"deeper"`))

	items, ok, err := a.Subagent(context.Background(), s, "toolu_1")
	if err != nil || !ok || render(items) != "user:u1:look around|agent:a1:found it" {
		t.Fatalf("got %q, %v, %v", render(items), ok, err)
	}
	if items, ok, _ := a.Subagent(context.Background(), s, "toolu_2"); !ok || render(items) != "user:u2:deeper" {
		t.Fatalf("nested: %q, %v", render(items), ok)
	}
	if _, ok, _ := a.Subagent(context.Background(), s, "toolu_3"); ok {
		t.Fatal("found a subagent no call started")
	}
}

func TestSubagentReadsTheEndOfALongTranscript(t *testing.T) {
	a := &Agent{Projects: t.TempDir()}
	s := app.SessionRef{ID: "s", Native: "01234567-89ab-cdef-0123-456789abcdef", Cwd: "/w"}
	dir := strings.TrimSuffix(a.TranscriptPath(s), ".jsonl") + "/subagents"
	_ = os.MkdirAll(dir, 0o700)
	_ = os.WriteFile(filepath.Join(dir, "agent-a.meta.json"), []byte(`{"toolUseId":"toolu_1"}`), 0o600)
	var b strings.Builder
	pad := strings.Repeat("x", 1<<20)
	for i := range 10 {
		b.WriteString(`{"uuid":"a` + string(rune('0'+i)) + `","isSidechain":true,"type":"assistant","message":{"content":[{"type":"text","text":"` + pad + `"}]}}` + "\n")
	}
	b.WriteString(`{"uuid":"last","isSidechain":true,"type":"assistant","message":{"content":[{"type":"text","text":"done"}]}}` + "\n")
	_ = os.WriteFile(filepath.Join(dir, "agent-a.jsonl"), []byte(b.String()), 0o600)
	items, ok, err := a.Subagent(context.Background(), s, "toolu_1")
	if err != nil || !ok || len(items) == 0 || len(items) > 8 || items[len(items)-1].GetId() != "last" {
		t.Fatalf("%d items, %v, %v", len(items), ok, err)
	}
}

func TestSubagentCallsAreDelegations(t *testing.T) {
	for _, tool := range []string{"Agent", "Task"} {
		items, err := (&Agent{}).Project([]byte(`{"type":"assistant","uuid":"a","message":{"content":[{"type":"tool_use","id":"toolu_1","name":"` + tool + `","input":{"description":"Look around","prompt":"look"}}]}}`))
		if err != nil || len(items) != 1 || items[0].GetToolCall().GetKind() != apppb.ToolKind_TOOL_KIND_DELEGATE {
			t.Fatalf("%s: %v, %v", tool, items, err)
		}
	}
}

func TestSubagentStateUsesOnlyTerminalEvidenceInItsOwnTail(t *testing.T) {
	a := &Agent{Projects: t.TempDir()}
	s := app.SessionRef{ID: "s", Native: "01234567-89ab-cdef-0123-456789abcdef", Cwd: "/w"}
	dir := strings.TrimSuffix(a.TranscriptPath(s), ".jsonl") + "/subagents"
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "agent-a.meta.json"), []byte(`{"toolUseId":"call"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "agent-a.jsonl")
	for _, tc := range []struct {
		name, tail string
		want       apppb.SubagentState
	}{
		{"running", `{"type":"assistant","uuid":"a","isSidechain":true,"message":{"content":[{"type":"tool_use","id":"t","name":"Read","input":{}}],"stop_reason":"tool_use"}}` + "\n", 0},
		{"interrupted", `{"type":"user","uuid":"u","isSidechain":true,"message":{"content":"[Request interrupted by user]"}}` + "\n", apppb.SubagentState_SUBAGENT_STATE_STOPPED},
		{"finished", `{"type":"assistant","uuid":"a","isSidechain":true,"message":{"content":[{"type":"text","text":"done"}],"stop_reason":"end_turn"}}` + "\n", apppb.SubagentState_SUBAGENT_STATE_DONE},
		{"partial", `{"type":"user","uuid":"u","isSidechain":true,"message":{"content":"[Request interrupted by user]"}}`, 0},
		{"resumed", `{"type":"user","uuid":"u","isSidechain":true,"message":{"content":"continue"}}` + "\n", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The oversized earlier line must not be decoded or retained.
			data := strings.Repeat("x", subagentEndBytes*2) + "\n" + tc.tail
			if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				got, err := a.SubagentState(t.Context(), s, "call")
				if err != nil || got != tc.want {
					t.Fatalf("state %v, error %v; want %v", got, err, tc.want)
				}
			}
		})
	}
	if got, err := a.SubagentState(t.Context(), s, "missing"); err != nil || got != 0 {
		t.Fatalf("missing: %v, %v", got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := a.SubagentState(ctx, s, "call"); err == nil {
		t.Fatal("ignored cancellation")
	}
}

func TestSubagentModelUsesOnlyTheChildAssistantRecord(t *testing.T) {
	a := &Agent{Projects: t.TempDir()}
	s := app.SessionRef{ID: "s", Native: "01234567-89ab-cdef-0123-456789abcdef", Cwd: "/w"}
	dir := strings.TrimSuffix(a.TranscriptPath(s), ".jsonl") + "/subagents"
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "agent-a.meta.json"), []byte(`{"toolUseId":"call"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	data := `{"type":"assistant","isSidechain":true,"message":{"model":"claude-haiku-child"}}` + "\n" +
		`{"type":"user","isSidechain":true,"message":{"model":"wrong"}}` + "\n" +
		`{"type":"assistant","message":{"model":"parent"}}` + "\n" +
		`{"type":"assistant","isSidechain":true,"message":{"model":"<synthetic>"}}` + "\n" +
		`{"type":"assistant","isSidechain":true,"message":{"model":"` + strings.Repeat("x", 257) + `"}}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "agent-a.jsonl"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := a.SubagentModel(t.Context(), s, "call"); err != nil || got != "claude-haiku-child" {
		t.Fatalf("model %q: %v", got, err)
	}
	if got, err := a.SubagentModel(t.Context(), s, "missing"); err != nil || got != "" {
		t.Fatalf("missing %q: %v", got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := a.SubagentModel(ctx, s, "call"); err == nil {
		t.Fatal("ignored cancellation")
	}
}
