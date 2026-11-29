package agentprocess

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestNpmShimPassesArgumentsWithoutShell(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "with spaces & symbols")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "node.exe"), binary, 0o700); err != nil {
		t.Fatal(err)
	}
	shim := filepath.Join(dir, "agent.cmd")
	if err := os.WriteFile(shim, []byte(`"%_prog%" "%dp0%\node_modules\agent\cli.js" %*`), 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{"hello & exit", `a"b`, "%PATH%", "spaces here", "line\nbreak", ""}
	cmd, err := Command(shim, args...)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Env = append(os.Environ(), "VANDRA_COMMAND_HELPER=1")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	want := append([]string{filepath.Join(dir, "node_modules", "agent", "cli.js")}, args...)
	if !slices.Equal(got, want) {
		t.Fatalf("argv %q, want %q", got, want)
	}
}

func TestUnsupportedBatchCommandIsRejected(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.cmd")
	if err := os.WriteFile(path, []byte("@echo arbitrary batch program"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Command(path, "prompt & command"); err == nil {
		t.Fatal("accepted arbitrary batch program")
	}
}
