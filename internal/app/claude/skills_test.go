package claude

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

func TestClaudeArgsAttachesSkillDirs(t *testing.T) {
	dir := t.TempDir()
	a := &Agent{Projects: dir}
	args := a.args(app.SessionRef{
		ID:        "aaaaaaaaaaaaaaaaaaaaaaaaaa",
		Cwd:       dir,
		SkillDirs: []string{"/tmp/vandra-bundle-1", "/tmp/vandra-bundle-2"},
	}, nil)
	if !slices.Contains(args, "--add-dir") || !slices.Contains(args, "/tmp/vandra-bundle-1") || !slices.Contains(args, "/tmp/vandra-bundle-2") {
		t.Fatalf("expected --add-dir for SkillDirs, got %v", args)
	}
}

func TestSkillDirChangesRestartAndResumeConversation(t *testing.T) {
	h := newHarness(t)
	bundleA := t.TempDir()
	bundleB := t.TempDir()
	steps := [][]string{
		nil,
		{bundleA},
		{bundleA}, // unchanged: reuses idle process
		{bundleB}, // changed: restarts with new --add-dir
		nil,       // cleared: restarts without --add-dir
	}
	for _, dirs := range steps {
		h.ref.SkillDirs = dirs
		if _, err := h.turn(ctx(t), "next"); err != nil {
			t.Fatal(err)
		}
	}
	log := h.logLines()
	if len(log) != 4 {
		t.Fatalf("expected 4 launches (1 reuse), got %d: %v", len(log), log)
	}
	if strings.Contains(log[0], "--add-dir") {
		t.Fatalf("initial launch unexpectedly had --add-dir: %s", log[0])
	}
	if !strings.Contains(log[1], "--add-dir "+bundleA) {
		t.Fatalf("second launch missing bundleA: %s", log[1])
	}
	if !strings.Contains(log[2], "--add-dir "+bundleB) || strings.Contains(log[2], bundleA) {
		t.Fatalf("third launch did not switch to bundleB: %s", log[2])
	}
	if strings.Contains(log[3], "--add-dir") {
		t.Fatalf("fourth launch should have cleared --add-dir: %s", log[3])
	}
	for _, line := range log[1:] {
		if !strings.Contains(line, "--resume="+native(h.ref)) {
			t.Fatalf("lost session on restart: %s", line)
		}
	}
}

func TestCarriedSkillDirsPreserveOutstandingWork(t *testing.T) {
	retireAt(t, time.Hour, time.Hour)
	h := heldHarness(t)
	bundleA := t.TempDir()
	bundleB := t.TempDir()
	h.ref.SkillDirs = []string{bundleA}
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
	h.ref.SkillDirs = []string{bundleB}
	if _, err := h.turn(ctx(t), "changed"); !errors.Is(err, errCarriesWork) {
		t.Fatalf("changed SkillDirs while carrying work: %v", err)
	}
	h.ref.SkillDirs = []string{bundleA}
	if _, err := h.turn(ctx(t), "again"); err != nil || h.launches() != 1 {
		t.Fatalf("lost carried process: %v, launches %d", err, h.launches())
	}
}
