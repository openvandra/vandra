//go:build claudereal

package claude

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/fakemodel"
	"github.com/Bowl42/vandra/internal/apppb"
)

func TestRealClaudeAutoMemory(t *testing.T) {
	for _, mode := range []string{"on", "off"} {
		t.Run(mode, func(t *testing.T) {
			const marker = "SYNTHETIC_MEMORY_9081"
			const prompt = "Remember the test preference for short summaries."
			home := t.TempDir()
			config := filepath.Join(home, ".claude")
			a := &Agent{Command: "claude", Projects: filepath.Join(config, "projects")}

			h := &harness{t: t, agent: a,
				ref:    app.SessionRef{ID: sid, Cwd: t.TempDir(), ClaudeAutoMemory: mode},
				answer: func(*apppb.Request) app.Answer { return app.Answer{Option: optionAllow} },
			}
			dir := filepath.Join(filepath.Dir(a.TranscriptPath(h.ref)), "memory")
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			index := filepath.Join(dir, "MEMORY.md")
			if err := os.WriteFile(index, []byte(marker), 0600); err != nil {
				t.Fatal(err)
			}
			// Simulate a model that saves a note only when Claude Code supplies
			// its project memory. A normal Write remains possible even with memory off.
			note := filepath.Join(dir, "preference.md")
			model := fakemodel.NewAnthropic(t, func(r fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
				block := fakemodel.Text("ok")
				if bytes.Contains(r.Body, []byte(marker)) && bytes.Contains(r.Body, []byte(prompt)) && len(r.ToolResults()) == 0 {
					block = fakemodel.ToolUse("toolu_memory", "Write", map[string]string{"file_path": note, "content": "Prefer short summaries."})
				}
				return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{block}}
			})
			realEnv(t, home, config, model.URL())
			t.Setenv("CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "1")
			_, err := h.turn(ctx(t), prompt)
			a.Close()
			if err != nil {
				t.Fatal(err)
			}
			reads := modelReads(t, model, prompt)
			if len(reads) == 0 {
				t.Fatal("no model request")
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "on" {
				if b, err := os.ReadFile(note); err != nil || string(b) != "Prefer short summaries." {
					t.Fatalf("missing control write: %q %v", b, err)
				}
			} else {
				for _, r := range model.Requests() {
					if bytes.Contains(r.Body, []byte(marker)) {
						t.Fatal("auto memory loaded with memory off")
					}
				}
				if b, err := os.ReadFile(index); err != nil || string(b) != marker || len(entries) != 1 {
					t.Fatalf("memory changed: %v %q %v", entries, b, err)
				}
			}
		})
	}
}
