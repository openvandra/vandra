package claude

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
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
