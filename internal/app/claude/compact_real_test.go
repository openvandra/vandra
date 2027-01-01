//go:build claudereal

package claude

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/autocompact"
	"github.com/openvandra/vandra/internal/app/internal/fakemodel"
	"github.com/openvandra/vandra/internal/apppb"
)

// Force tool calls in one turn. A change in the CLI's reserve that
// moves native compaction outside the bracket must break this test.
func TestRealClaudeCompactionWindow(t *testing.T) {
	const lowEnv = `{"env":{"CLAUDE_CODE_AUTO_COMPACT_WINDOW":"150000"}}`
	for _, tc := range []struct {
		name, settings string
		window, target int64
		managed        bool
	}{
		{"own", lowEnv, 1000000, 320000, true},
		{"small", lowEnv, 200000, 154000, true},
		{"alias capacity", `{}`, 128000, 95000, false},
		{"alias lower env", `{"env":{"CLAUDE_CODE_AUTO_COMPACT_WINDOW":"110000"}}`, 128000, 77000, false},
		{"alias lower window", `{"autoCompactWindow":110000}`, 128000, 77000, false},
		{"alias higher window", `{"autoCompactWindow":180000}`, 128000, 95000, false},
		{"project local lower", `{}`, 128000, 77000, false},
		{"project local higher", `{}`, 128000, 95000, false},
		{"unix variants unknown", `{}`, 1000000, 167000, false},
		{"unix variants capped", `{}`, 128000, 95000, false},
		{"gateway", lowEnv, 128000, 95000, true},
		{"minimum", lowEnv, 100000, 67000, true},
		{"user env", lowEnv, 200000, 117000, false},
		{"user window", `{"autoCompactWindow":150000}`, 200000, 117000, false},
		{"capacity", `{"env":{"CLAUDE_CODE_AUTO_COMPACT_WINDOW":"333000"}}`, 200000, 167000, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const marker = "SYNTHETIC_WINDOW_CHECK"
			// Start below both case variants, then check for premature
			// compaction before crossing the canonical window's boundary.
			variants := tc.name == "unix variants unknown" || tc.name == "unix variants capped"
			inputs := []int64{tc.target - 1500, tc.target + 1500}
			if variants {
				inputs = append([]int64{70000}, inputs...)
			}
			var calls atomic.Int32
			model := fakemodel.NewAnthropic(t, func(r fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
				if slices.Contains(r.Tools, "Bash") && bytes.Contains(r.Body, []byte(marker)) {
					if n := int(calls.Add(1)); n <= len(inputs) {
						input := inputs[n-1]
						block := fakemodel.ToolUse(fmt.Sprintf("toolu_test_%d", n), "Bash", map[string]string{"command": "echo ok"})
						return fakemodel.AnthropicReply{InputTokens: input, Blocks: []fakemodel.Block{block}}
					}
				}
				return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("Summary complete.")}}
			})
			home := t.TempDir()
			config := filepath.Join(home, ".claude")
			if err := os.MkdirAll(config, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(config, "settings.json"), []byte(tc.settings), 0600); err != nil {
				t.Fatal(err)
			}
			realEnv(t, home, config, model.URL())
			t.Setenv("CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "1")
			t.Setenv("ANTHROPIC_MODEL", "claude-opus-4-8[1m]")
			a := &Agent{Command: "claude", Projects: filepath.Join(config, "projects")}
			defer a.Close()
			h := &harness{t: t, agent: a, ref: app.SessionRef{ID: sid, Cwd: t.TempDir()},
				answer: func(*apppb.Request) app.Answer { return app.Answer{Option: optionAllow} }}
			if tc.name == "project local lower" || tc.name == "project local higher" {
				dir := filepath.Join(h.ref.Cwd, ".claude")
				writeSettings(t, dir, `{"env":{"CLAUDE_CODE_AUTO_COMPACT_WINDOW":"115000"}}`)
				value := "110000"
				if tc.name == "project local higher" {
					value = "180000"
				}
				if err := os.WriteFile(filepath.Join(dir, "settings.local.json"), []byte(`{"env":{"CLAUDE_CODE_AUTO_COMPACT_WINDOW":"`+value+`"}}`), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if variants {
				t.Setenv(nativeWindow, "200000")
				writeSettings(t, filepath.Join(h.ref.Cwd, ".claude"), variantWindows)
			}
			if tc.name != "own" && tc.name != "unix variants unknown" {
				p := secretProvider(t, apppb.ProviderKind_PROVIDER_KIND_ENDPOINT, "synthetic")
				p.BaseURL, p.ContextWindow = model.URL(), tc.window
				h.ref.Provider = p
				if tc.name == "gateway" || tc.name == "minimum" {
					t.Setenv("ANTHROPIC_MODEL", "gateway-model")
				}
			}
			if tc.managed {
				h.ref.IdleCompact = true
				h.ref.IdleCompactThreshold = autocompact.Target{Tokens: autocompact.Default, UseDefault: true}.Limit(tc.window)
			}
			c, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			if _, err := h.turn(c, marker); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(a.TranscriptPath(h.ref))
			if err != nil {
				t.Fatal(err)
			}
			var boundaries []int64
			for line := range bytes.SplitSeq(data, []byte("\n")) {
				for _, u := range (meter{}).Line(line) {
					if u.Boundary != nil && u.Boundary.Trigger == "auto" {
						boundaries = append(boundaries, u.Boundary.GetBeforeTokens())
					}
				}
			}
			t.Logf("idle %d, native %v, capacity %d", h.ref.IdleCompactThreshold, boundaries, tc.window)
			if tc.managed {
				if len(boundaries) != 0 || calls.Load() < int32(len(inputs)) {
					t.Fatalf("unexpected native compaction or incomplete loop: %v (%d calls)", boundaries, calls.Load())
				}
				return
			}
			if len(boundaries) != 1 || boundaries[0] <= h.ref.IdleCompactThreshold || boundaries[0] >= tc.window ||
				boundaries[0] < tc.target || boundaries[0] > tc.target+3000 {
				t.Fatalf("expected one native boundary near %d after the final tool call, got %v (%d requests)", tc.target, boundaries, calls.Load())
			}
		})
	}
}
