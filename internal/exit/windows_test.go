package exit

import (
	"os"
	"path/filepath"
	"testing"
)

func window(w *Windows, agent, provider, model string) int64 {
	for _, e := range w.of(agent) {
		if e.GetProvider() == provider && e.GetModel() == model {
			return e.GetWindow()
		}
	}
	return 0
}

// An Exit that restarts still lists the windows its engines reported, and
// the latest report is what it keeps.
func TestWindowsKeptAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "windows.json")
	var before Windows
	before.Keep(path)
	before.Learn("claude", "", "synthetic-a", 200_000)
	before.Learn("claude", "", "synthetic-a", 1_000_000)
	before.Learn("codex", "endpoint", "synthetic-b", 400_000)

	var after Windows
	after.Keep(path)
	if got := window(&after, "claude", "", "synthetic-a"); got != 1_000_000 {
		t.Fatalf("claude window after restart = %d", got)
	}
	if got := window(&after, "codex", "endpoint", "synthetic-b"); got != 400_000 {
		t.Fatalf("codex window after restart = %d", got)
	}
}

// A file that cannot be read leaves the Exit running with no windows, and
// what it learns next replaces the file.
func TestWindowsCorruptFileIgnored(t *testing.T) {
	path := filepath.Join(t.TempDir(), "windows.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	var w Windows
	w.Keep(path)
	if got := w.of("claude"); len(got) != 0 {
		t.Fatalf("windows from a corrupt file: %v", got)
	}
	w.Learn("claude", "", "synthetic-a", 200_000)
	var again Windows
	again.Keep(path)
	if got := window(&again, "claude", "", "synthetic-a"); got != 200_000 {
		t.Fatalf("window after rewrite = %d", got)
	}
}
