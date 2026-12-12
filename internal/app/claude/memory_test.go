package claude

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Bowl42/vandra/internal/apppb"
)

func TestMemorySettingsKeepProvider(t *testing.T) {
	p := secretProvider(t, apppb.ProviderKind_PROVIDER_KIND_ENDPOINT, "synthetic")
	for _, memory := range []string{"on", "off"} {
		args := sessionSettings(p, memory)
		var settings struct {
			AutoMemoryEnabled *bool
			Env               map[string]string
			APIKeyHelper      string
		}
		if len(args) != 2 || args[0] != "--settings" || json.Unmarshal([]byte(args[1]), &settings) != nil ||
			settings.AutoMemoryEnabled == nil || *settings.AutoMemoryEnabled != (memory == "on") ||
			settings.Env["ANTHROPIC_BASE_URL"] != p.BaseURL || settings.APIKeyHelper == "" {
			t.Fatalf("%s: %v", memory, args)
		}
	}
	const disabled = "CLAUDE_CODE_DISABLE_AUTO_MEMORY=1"
	for memory, want := range map[string][]string{"": {"PATH=/bin", disabled}, "on": {"PATH=/bin"}, "off": {"PATH=/bin", disabled}} {
		if got := memoryEnv([]string{"PATH=/bin", disabled}, memory); !slices.Equal(got, want) {
			t.Fatalf("%s: %v", memory, got)
		}
	}
	if !slices.Contains(memoryEnv(nil, "off"), disabled) {
		t.Fatal("missing disable flag")
	}
}

func TestMemoryChangesResumeTheConversation(t *testing.T) {
	h := newHarness(t)
	for _, memory := range []string{"", "off", "off", "on", ""} {
		h.ref.ClaudeAutoMemory = memory
		if _, err := h.turn(ctx(t), "next"); err != nil {
			t.Fatal(err)
		}
	}
	log := h.logLines()
	if len(log) != 4 || !strings.Contains(log[1], `"autoMemoryEnabled":false`) || !strings.Contains(log[2], `"autoMemoryEnabled":true`) || strings.Contains(log[3], "--settings") {
		t.Fatalf("launches %v", log)
	}
	for _, line := range log[1:] {
		if !strings.Contains(line, "--resume="+native(h.ref)) {
			t.Fatalf("lost session: %s", line)
		}
	}
}
