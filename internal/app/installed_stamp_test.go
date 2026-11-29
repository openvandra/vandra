//go:build !windows

package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProgramStampTellsMissingInaccessibleAndChanged(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	if s := ProgramStamp("fake-agent"); s != "" {
		t.Fatalf("missing: %q", s)
	}
	path := filepath.Join(bin, "fake-agent")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	inaccessible := ProgramStamp("fake-agent")
	if !strings.HasPrefix(inaccessible, stampInaccessible) {
		t.Fatalf("not executable: %q", inaccessible)
	}
	if err := os.Chmod(path, 0o755); err != nil {
		t.Fatal(err)
	}
	was := ProgramStamp("fake-agent")
	if was == "" || was == inaccessible {
		t.Fatalf("available: %q", was)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho upgraded\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if now := ProgramStamp("fake-agent"); now == was || now == "" {
		t.Fatalf("changed: %q, was %q", now, was)
	}
}
