//go:build claudereal

package claude

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/fakemodel"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestRealClaudeAutoMemory(t *testing.T) {
	for _, tc := range []struct {
		name, mode      string
		explicit, fresh bool
	}{
		{"on", "on", false, false},
		{"on empty directory", "on", false, true},
		{"off empty directory", "off", false, true},
		{"off", "off", false, false},
		{"off with project imports and explicit write", "off", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const marker = "SYNTHETIC_MEMORY_9081"
			const prompt = "Remember the test preference for short summaries."
			home := t.TempDir()
			config := filepath.Join(home, ".claude")
			a := &Agent{Command: "claude", Projects: filepath.Join(config, "projects")}

			h := &harness{t: t, agent: a,
				ref:    app.SessionRef{ID: sid, Cwd: t.TempDir(), ClaudeAutoMemory: tc.mode},
				answer: func(*apppb.Request) app.Answer { return app.Answer{Option: optionAllow} },
			}
			dir := filepath.Join(filepath.Dir(a.TranscriptPath(h.ref)), "memory")
			if err := os.MkdirAll(config, 0700); err != nil {
				t.Fatal(err)
			}
			// Require both overrides for on. Exercise off against an enabled user setting.
			t.Setenv("CLAUDE_CODE_DISABLE_AUTO_MEMORY", "")
			userSettings := `{"autoMemoryEnabled":true}`
			if tc.mode == "on" {
				t.Setenv("CLAUDE_CODE_DISABLE_AUTO_MEMORY", "1")
				userSettings = `{"autoMemoryEnabled":false}`
			}
			if err := os.WriteFile(filepath.Join(config, "settings.json"), []byte(userSettings), 0600); err != nil {
				t.Fatal(err)
			}
			index := filepath.Join(dir, "MEMORY.md")
			if !tc.fresh {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(index, []byte(marker), 0600); err != nil {
					t.Fatal(err)
				}
			}
			const localMarker = "LOCAL_RULE_6271"
			if tc.explicit {
				if err := os.WriteFile(filepath.Join(h.ref.Cwd, "shared.md"), []byte(localMarker), 0600); err != nil {
					t.Fatal(err)
				}
				rules := "@shared.md\n@" + index + "\n"
				if err := os.WriteFile(filepath.Join(h.ref.Cwd, "CLAUDE.md"), []byte(rules), 0600); err != nil {
					t.Fatal(err)
				}
			}
			// Only the explicit tool control asks for a write. In the other
			// cases any filesystem change comes from Claude Code itself.
			note := filepath.Join(dir, "preference.md")
			request := prompt
			if tc.explicit {
				request = "Write a preference note in the memory directory."
			}
			model := fakemodel.NewAnthropic(t, func(r fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
				block := fakemodel.Text("ok")
				if tc.explicit && bytes.Contains(r.Body, []byte(request)) && len(r.ToolResults()) == 0 {
					block = fakemodel.ToolUse("toolu_memory", "Write", map[string]string{"file_path": note, "content": "Prefer short summaries."})
				}
				return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{block}}
			})
			realEnv(t, home, config, model.URL())
			t.Setenv("CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "1")
			_, err := h.turn(ctx(t), request)
			a.Close()
			if err != nil {
				t.Fatal(err)
			}
			var sent, loaded, imported bool
			for _, r := range model.Requests() {
				if bytes.Contains(r.Body, []byte(marker)) {
					if tc.mode == "off" {
						t.Fatal("MEMORY.md reached the model with auto memory off")
					}
					loaded = true
				}
				if bytes.Contains(r.Body, []byte(request)) {
					sent = true
					imported = imported || bytes.Contains(r.Body, []byte(localMarker))
				}
			}
			if !sent {
				t.Fatal("no model request carrying the prompt")
			}
			if tc.fresh {
				// Even with no MEMORY.md to read and no tool call, Claude Code
				// creates the memory directory on startup only when enabled.
				info, err := os.Stat(dir)
				if tc.mode == "off" && !os.IsNotExist(err) {
					t.Fatalf("unexpected memory directory: %v", err)
				}
				if tc.mode == "on" && (err != nil || !info.IsDir()) {
					t.Fatalf("no control directory: %v", err)
				}
				return
			}
			if tc.mode == "on" && !loaded {
				t.Fatal("control request did not load MEMORY.md")
			}
			if tc.explicit && !imported {
				t.Fatal("project-local import did not reach the model")
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if tc.explicit {
				if b, err := os.ReadFile(note); err != nil || string(b) != "Prefer short summaries." {
					t.Fatalf("missing control write: %q %v", b, err)
				}
			} else {
				if b, err := os.ReadFile(index); err != nil || string(b) != marker || len(entries) != 1 {
					t.Fatalf("memory changed: %v %q %v", entries, b, err)
				}
			}
		})
	}
}
