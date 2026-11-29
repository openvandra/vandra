package claude

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestModelChangeStartsClaudeCodeAgainWithIt(t *testing.T) {
	h := newHarness(t)
	h.ref.Model, h.ref.Effort = "sonnet", "low"
	for _, p := range []string{"one", "two"} {
		if _, err := h.turn(ctx(t), p); err != nil {
			t.Fatal(err)
		}
	}
	h.ref.Model, h.ref.Effort = "", "high"
	if _, err := h.turn(ctx(t), "three"); err != nil {
		t.Fatal(err)
	}
	log := h.logLines()
	if len(log) != 2 || !strings.Contains(log[0], "--model sonnet --effort low") ||
		strings.Contains(log[1], "--model") || !strings.Contains(log[1], "--effort high --resume=") {
		t.Fatalf("launches %q", log)
	}
}

func TestTurnFailsUnlessClaudeCodeUsesTheModelChosen(t *testing.T) {
	h := newHarness(t)
	h.ref.Model = "stubborn"
	if _, err := h.turn(ctx(t), "one"); err == nil || !strings.Contains(err.Error(), "asked for model stubborn, runs claude-other") {
		t.Fatalf("turn: %v", err)
	}
	h.ref.Model = ""
	if _, err := h.turn(ctx(t), "two"); err != nil {
		t.Fatalf("after a refused model: %v", err)
	}
}

func TestUpgradeStartsClaudeCodeAgainWithTheNewProgram(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("its programs are shell scripts")
	}
	h := newHarness(t)
	dir := t.TempDir()
	h.agent.Command = filepath.Join(dir, "claude")
	install := func(version string) {
		b, err := os.ReadFile(os.Args[0])
		if err != nil {
			t.Fatal(err)
		}
		program := filepath.Join(dir, version)
		if err := os.WriteFile(program, b, 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(h.agent.Command)
		if err := os.Symlink(program, h.agent.Command); err != nil {
			t.Fatal(err)
		}
	}
	install("1.0")
	for _, p := range []string{"one", "two"} {
		if _, err := h.turn(ctx(t), p); err != nil {
			t.Fatal(err)
		}
	}
	install("2.0")
	if _, err := h.turn(ctx(t), "three"); err != nil {
		t.Fatal(err)
	}
	log := h.logLines()
	if len(log) != 2 || strings.Contains(log[0], "--resume") || !strings.Contains(log[1], "--resume=") {
		t.Fatalf("launches %q", log)
	}
}
