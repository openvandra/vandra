package claude

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestMemorySettingsKeepProvider(t *testing.T) {
	p := secretProvider(t, apppb.ProviderKind_PROVIDER_KIND_ENDPOINT, "synthetic")
	for _, memory := range []string{"on", "off"} {
		args := mustSettings(t, p, memory)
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

func mustSettings(t *testing.T, p *app.Provider, mode string) []string {
	t.Helper()
	args, err := sessionSettings(p, mode, nil)
	if err != nil {
		t.Fatal(err)
	}
	return args
}

func TestMemoryRejectsUnknownMode(t *testing.T) {
	if mustSettings(t, nil, "default") != nil {
		t.Fatal("default injected settings")
	}
	h := newHarness(t)
	h.ref.ClaudeAutoMemory = "invalid"
	if _, err := h.turn(ctx(t), "hello"); err == nil || !strings.Contains(err.Error(), "claude_auto_memory") {
		t.Fatalf("invalid mode: %v", err)
	}
}

func TestCarriedMemorySurvivesNodeRestart(t *testing.T) {
	retireAt(t, time.Hour, time.Hour)
	h := heldHarness(t)
	h.ref.ClaudeAutoMemory = "off"
	h.agent.PruneAround(known(true))
	if _, err := h.turn(ctx(t), "before"); err != nil {
		t.Fatal(err)
	}
	h.agent.Detach()
	next := h.nextNode()
	next.PruneAround(func(string) (bool, bool) { return false, false })
	next.Woken(func(string) {})
	h.agent = next
	if _, err := h.turn(ctx(t), "same"); err != nil {
		t.Fatal(err)
	}
	h.ref.ClaudeAutoMemory = "on"
	if _, err := h.turn(ctx(t), "changed"); !errors.Is(err, errCarriesWork) {
		t.Fatalf("changed memory while carrying work: %v", err)
	}
	h.ref.ClaudeAutoMemory = "off"
	if _, err := h.turn(ctx(t), "again"); err != nil || h.launches() != 1 {
		t.Fatalf("lost carried process: %v, launches %d", err, h.launches())
	}
}
