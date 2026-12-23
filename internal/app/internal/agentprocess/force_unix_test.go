//go:build darwin || linux

package agentprocess

import (
	"context"
	"os"
	"testing"
)

// With its agent not found, a holder is left to be tried again: ended, the
// agent would go on with nothing to tell of it.
func TestForceSocketLeavesAHolderWhoseAgentIsNotFound(t *testing.T) {
	h, spec := wedgedHolder(t)
	h.Release()
	path := os.Getenv("PATH")
	// Processes are listed with ps.
	t.Setenv("PATH", t.TempDir())
	if err := ForceSocket(context.Background(), spec.Socket); err == nil {
		t.Fatal("said to have ended")
	}
	stay(t, h.agent, h.holder)
	t.Setenv("PATH", path)
	endsOn(t, h, spec)
}
