package agentprocess

import (
	"os"
	"path/filepath"
	"testing"
)

func TestScopeLauncherGetsOnlyManagerEnvironment(t *testing.T) {
	t.Setenv("SYNTHETIC_AGENT_CONFIG", "private")
	t.Setenv("XDG_RUNTIME_DIR", "manager")
	runner := filepath.Join(t.TempDir(), "systemd-run")
	script := `#!/bin/sh
test -z "$SYNTHETIC_AGENT_CONFIG" && test "$XDG_RUNTIME_DIR" = manager && /bin/grep -q 'SYNTHETIC_AGENT_CONFIG=expected' && echo ok
`
	if err := os.WriteFile(runner, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	ready := make(chan error, 1)
	if err := spawnHolder([]string{runner}, Spec{Env: []string{"SYNTHETIC_AGENT_CONFIG=expected"}}, ready); err != nil {
		t.Fatal(err)
	}
	if err := <-ready; err != nil {
		t.Fatal(err)
	}
}
