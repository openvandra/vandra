package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/codex"
)

func TestStandaloneCodexHomeRequiresExplicitPathWithoutInstructions(t *testing.T) {
	personal := t.TempDir()
	t.Setenv("HOME", personal)
	for _, path := range []string{"", "relative-home", filepath.Join(personal, ".codex")} {
		t.Setenv("CODEX_HOME", path)
		if _, err := exitCodexHome(); err == nil {
			t.Fatal("implicit, relative or personal home accepted")
		}
	}
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	if _, err := exitCodexHome(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"AGENTS.md", "AGENTS.override.md"} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(home, name)
			// Checking presence must not need to read its contents.
			if err := os.WriteFile(path, []byte("synthetic private instructions"), 0o000); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = os.Remove(path) }()
			if _, err := exitCodexHome(); err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "expose") {
				t.Fatalf("instructions: %v", err)
			}
		})
	}
}

func TestStandaloneCodexRechecksInstructionsBeforeServing(t *testing.T) {
	home := t.TempDir()
	agent := &exitCodex{Agent: &codex.Agent{Home: home}}
	if err := checkExitCodexHome(home); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "AGENTS.md")
	if err := os.WriteFile(path, []byte("synthetic instructions added after startup"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := agent.Serve(t.Context(), app.BridgeCaller{}, nil, nil, nil); err == nil || err.Error() != "standalone Codex unavailable" {
		t.Fatalf("serve: %v", err)
	}
}

func TestStandaloneCodexStartupReportsHomeRefusal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("standalone Exit hosting is not supported on Windows")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "codex"), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("CODEX_HOME", "")
	// A standalone Exit links Claude Code's sessions into its RAM area.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	engines, err := openExitEngines(t.Context(), dir, "", false, app.NativeSignIn{}, "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer engines.close()
	if engines.plugins["codex"] != nil || engines.states["codex"].State != "unavailable" {
		t.Fatalf("startup status: %v", engines.states["codex"])
	}
}
