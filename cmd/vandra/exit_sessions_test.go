package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestClaudeSessionsLinkedIntoRAM(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Exits keep RAM storage on Linux and macOS")
	}
	config, ram := t.TempDir(), t.TempDir()
	sessions := filepath.Join(config, "sessions")
	for name, body := range map[string]string{
		filepath.Join(sessions, "4242.json"):          "{}",
		filepath.Join(sessions, "4242.synthetic.key"): "synthetic",
		filepath.Join(config, ".credentials.json"):    "synthetic sign-in",
	} {
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 { // and again, as each start does
		if err := linkClaudeSessions(config, ram); err != nil {
			t.Fatal(err)
		}
	}
	real, err := filepath.EvalSymlinks(sessions)
	ramReal, _ := filepath.EvalSymlinks(ram)
	if err != nil || !strings.HasPrefix(real, ramReal+string(filepath.Separator)) {
		t.Fatalf("sessions at %q", real)
	}
	if entries, _ := os.ReadDir(sessions); len(entries) != 0 {
		t.Fatal("earlier session records kept")
	}
	if b, err := os.ReadFile(filepath.Join(config, ".credentials.json")); err != nil || string(b) != "synthetic sign-in" {
		t.Fatal("sign-in touched")
	}

	other := t.TempDir()
	if err := os.Mkdir(filepath.Join(other, "sessions"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "sessions", "notes.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if linkClaudeSessions(other, ram) == nil {
		t.Fatal("removed a sessions folder holding more than session records")
	}
}

// Without the declaration, a configuration even named by CLAUDE_CONFIG_DIR
// may be the person's: its session records stay, and so does RAM storage.
func TestUndeclaredClaudeSessionsLeftAlone(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Exits keep RAM storage on Linux and macOS")
	}
	config, ram := t.TempDir(), t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	sessions := filepath.Join(config, "sessions")
	files := map[string]string{"4242.json": "{}", "4242.synthetic.key": "synthetic", "notes.txt": "unknown"}
	if err := os.Mkdir(sessions, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(sessions, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, declared := range []string{"", "0", "true"} {
		t.Setenv(dedicatedConfig, declared)
		if err := dedicateClaudeSessions(ram); err != nil {
			t.Fatalf("%q: undeclared configuration left baseline storage: %v", declared, err)
		}
		if st, err := os.Lstat(sessions); err != nil || !st.IsDir() {
			t.Fatalf("%q: sessions replaced", declared)
		}
		for name, body := range files {
			if b, err := os.ReadFile(filepath.Join(sessions, name)); err != nil || string(b) != body {
				t.Fatalf("%q: %s touched", declared, name)
			}
		}
	}
	// Declared, it is linked; an unknown entry refuses, leaving it whole.
	t.Setenv(dedicatedConfig, "1")
	if dedicateClaudeSessions(ram) == nil {
		t.Fatal("linked over an unknown entry")
	}
	for name := range files {
		if _, err := os.Lstat(filepath.Join(sessions, name)); err != nil {
			t.Fatalf("refused link removed %s", name)
		}
	}
	if err := os.Remove(filepath.Join(sessions, "notes.txt")); err != nil {
		t.Fatal(err)
	}
	if err := dedicateClaudeSessions(ram); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Lstat(sessions); err != nil || st.Mode()&os.ModeSymlink == 0 {
		t.Fatal("declared configuration not linked")
	}
}
