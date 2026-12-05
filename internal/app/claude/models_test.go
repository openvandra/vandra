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

// Models are listed as Claude Code's own picker names them, "swift"
// standing for its latest Swift, each with the model it runs as now; the
// default by none. Rows that run no one model are left out.
func TestModelsAreListedByClaudeCodesOwnNames(t *testing.T) {
	h := newHarness(t)
	models, err := h.agent.Models(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, m := range models {
		ids = append(ids, m.GetId()+"="+m.GetName()+">"+m.GetResolved())
	}
	if strings.Join(ids, " ") != "=Default>model-swift swift=Swift>model-swift swift-latest=Swift latest>model-swift haiku=Haiku>model-haiku" || models[0].GetStandsFor() != "Swift" {
		t.Fatalf("models %q, default standing for %q", ids, models[0].GetStandsFor())
	}
}

// A session that picked an alias runs it as Claude Code resolves it, even
// on a turn before any listing: the alias is passed unchanged, and the
// model Claude Code reports running is the one its own list resolves it to.
func TestAliasRunsAsClaudeCodeResolvesIt(t *testing.T) {
	h := newHarness(t)
	h.ref.Model = "swift"
	if _, err := h.turn(ctx(t), "one"); err != nil {
		t.Fatal(err)
	}
	if log := h.logLines(); !strings.Contains(log[len(log)-1], "--model swift") {
		t.Fatalf("launches %q", log)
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
