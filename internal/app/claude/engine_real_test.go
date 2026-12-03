//go:build bridgereal

package claude

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/app/internal/fakemodel"
)

func TestRealEngineExcludesHostConfiguration(t *testing.T) {
	home := t.TempDir()
	config := filepath.Join(home, ".claude")
	marker := filepath.Join(home, "hook-ran")
	for path, text := range map[string]string{
		"CLAUDE.md":             "HOST_ONLY_global_instructions",
		"rules/host.md":         "HOST_ONLY_rule",
		"skills/host/SKILL.md":  "---\nname: host\ndescription: HOST_ONLY_skill\n---\nHOST_ONLY_body",
		"agents/host.md":        "---\nname: host\ndescription: HOST_ONLY_agent\n---\nHOST_ONLY_body",
		"output-styles/host.md": "---\nname: host\ndescription: HOST_ONLY_style\n---\nHOST_ONLY_body",
		"settings.json":         `{"outputStyle":"host","env":{"HOST_ONLY_SETTING":"yes"},"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"touch ` + marker + `"}]}]}}`,
	} {
		path = filepath.Join(config, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	model := fakemodel.NewAnthropic(t, func(fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
		return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("BRIDGE_RESPONSE_SENTINEL")}}
	})
	for key, value := range map[string]string{
		"HOME": home, "CLAUDE_CONFIG_DIR": config,
		"ANTHROPIC_API_KEY": "synthetic-key", "ANTHROPIC_BASE_URL": model.URL(),
		"ANTHROPIC_MODEL": "claude-fake", "ANTHROPIC_SMALL_FAST_MODEL": "claude-fake",
		"DISABLE_AUTOUPDATER": "1", "DISABLE_TELEMETRY": "1", "DISABLE_ERROR_REPORTING": "1",
	} {
		t.Setenv(key, value)
	}
	a := &Agent{Command: "claude", Projects: filepath.Join(config, "projects"), Engine: filepath.Join(home, "engine")}
	t.Cleanup(a.Close)
	turn := &apppb.BridgeTurn{System: "BRIDGE_SYSTEM_SENTINEL", Model: "claude-fake", Items: []*apppb.BridgeItem{user("BRIDGE_PROMPT_SENTINEL")}}
	got := serve(t, a, turn)
	if got.text != "BRIDGE_RESPONSE_SENTINEL" {
		t.Fatalf("answer: %+v", got)
	}
	requests := model.Requests()
	if len(requests) == 0 {
		t.Fatal("no model request")
	}
	for _, req := range requests {
		if bytes.Contains(req.Body, []byte("HOST_ONLY")) {
			t.Fatalf("host config reached model: %s", req.Body)
		}
		if !strings.Contains(req.System, turn.System) {
			t.Fatal("caller instructions lost")
		}
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("host hook ran")
	}
	if past, err := a.History(context.Background(), 10); err != nil || len(past) != 0 {
		t.Fatalf("history: %v, %v", past, err)
	}
	if err := a.Release(context.Background(), callerA.Session); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(a.Engine); !os.IsNotExist(err) {
		t.Fatalf("engine retained: %v", err)
	}
	folders, err := os.ReadDir(a.Projects)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := filepath.WalkDir(config, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.Contains(b, []byte("BRIDGE_")) {
			t.Errorf("conversation retained in %s", path)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(folders) != 0 {
		t.Fatalf("engine projects retained: %v", folders)
	}
}
