package claude

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func TestRunRemovesOnlyItsProcessRecords(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"42.json", "42.abc.key", "420.json", "4.json", "42.json.bak", "42.a.b.key", "notes.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	elsewhere := filepath.Join(t.TempDir(), "kept")
	if err := os.WriteFile(elsewhere, []byte("synthetic"), 0o600); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(elsewhere, filepath.Join(dir, "42.link.key")); err != nil {
			t.Fatal(err)
		}
	}
	removeSessionRecords(dir, 42)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var left []string
	for _, e := range entries {
		left = append(left, e.Name())
	}
	want := []string{"4.json", "42.a.b.key", "42.json.bak", "420.json", "notes.txt"}
	if runtime.GOOS != "windows" {
		want = append(want, "42.link.key")
	}
	slices.Sort(left)
	slices.Sort(want)
	if !slices.Equal(left, want) {
		t.Fatalf("left %q", left)
	}
	if _, err := os.Stat(elsewhere); err != nil {
		t.Fatal("followed a link")
	}
}
