//go:build darwin || linux

package agentprocess

import (
	"context"
	"errors"
	"runtime"
	"testing"
)

// With its agent not found, a holder is left to be tried again: ended, the
// agent would go on with nothing to tell of it.
func TestForceSocketLeavesAHolderWhoseAgentIsNotFound(t *testing.T) {
	h, spec := wedgedHolder(t)
	h.Release()
	find := findAgents
	defer func() { findAgents = find }()
	findAgents = func(context.Context, int) ([]int, error) { return nil, errors.New("not listed") }
	if err := ForceSocket(context.Background(), spec.Socket); err == nil {
		t.Fatal("said to have ended")
	}
	stay(t, h.agent, h.holder)
	findAgents = find
	endsOn(t, h, spec)
}

// A container may have no ps.
func TestForceSocketNeedsNoPsOnLinux(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("processes are listed with ps here")
	}
	h, spec := wedgedHolder(t)
	h.Release()
	t.Setenv("PATH", t.TempDir())
	endsOn(t, h, spec)
}
