//go:build darwin || linux

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExitRAMLegacyMigration(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	kept := filepath.Join(dir, "agents", "claude", "engine", "kept")
	project := filepath.Join(kept, "id", "project")
	projects := filepath.Join(home, ".claude", "projects")
	for _, p := range []string{project, projects} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	outside := filepath.Join(filepath.Dir(kept), "native.key")
	for _, path := range []string{outside, filepath.Join(project, "id.jsonl"), filepath.Join(projects, "file")} {
		if err := os.WriteFile(path, []byte("synthetic"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(project, "escape")); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{
		"old": project, "dangling": kept + "/missing/project", "other": kept + "-other/id/project",
		"escape": kept + "/../id/project", "relative": "id/project",
	} {
		if err := os.Symlink(target, filepath.Join(projects, name)); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := sweepLegacyKept(dir); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{kept, projects + "/old", projects + "/dangling"} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("legacy path survived: %s", path)
		}
	}
	for _, path := range []string{outside, projects + "/file", projects + "/other", projects + "/escape", projects + "/relative"} {
		if _, err := os.Lstat(path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestExitRAMLegacyRejectsRedirects(t *testing.T) {
	for _, part := range []string{"exit", "agents", "agents/claude", "agents/claude/engine", "agents/claude/engine/kept"} {
		dir := t.TempDir()
		path := filepath.Join(dir, part)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(t.TempDir(), path); err != nil {
			t.Fatal(err)
		}
		if part == "exit" {
			dir = path
		}
		if sweepLegacyKept(dir) == nil {
			t.Fatalf("accepted link at %s", part)
		}
	}
}
