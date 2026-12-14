package agentplugin

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// programAgent says, as its resume command, the program it runs and the
// search path it was given.
type programAgent struct {
	testAgent
	command string
}

func (a programAgent) Resume() string { return a.command + "|" + os.Getenv("PATH") }

func TestAPluginRunsTheProgramItIsGivenOrNone(t *testing.T) {
	t.Setenv(asPlugin, "")
	dir := t.TempDir()
	program := filepath.Join(dir, "agent")
	if err := os.WriteFile(program, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	extra := filepath.Join(dir, "runtime")
	p, err := Start(t.Context(), "test", []string{os.Args[0]}, Init{ExtraEnv: []string{asPlugin + "=program"}, Dir: t.TempDir(), Program: program, Path: []string{extra}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	if got := p.Resume(); !strings.HasPrefix(got, program+"|"+extra+string(os.PathListSeparator)) {
		t.Fatalf("runs %q", got)
	}
	_, err = Start(t.Context(), "test", []string{os.Args[0]}, Init{ExtraEnv: []string{asPlugin + "=program"}, Dir: t.TempDir(), Program: filepath.Join(dir, "gone")})
	if err == nil || !strings.Contains(err.Error(), "is missing") {
		t.Fatalf("a missing program chosen: %v", err)
	}
}
