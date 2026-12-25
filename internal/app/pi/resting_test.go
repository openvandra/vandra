//go:build !windows

package pi

import (
	"errors"
	"os"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
)

func TestStopRestingEndsTheProcessesHeldBetweenTurns(t *testing.T) {
	// A socket's path is short: under /tmp rather than the test's dir.
	holds, err := os.MkdirTemp("/tmp", "vh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(holds) })
	a := &Agent{Holds: holds}
	socket, err := a.socket("session")
	if err != nil {
		t.Fatal(err)
	}
	h, err := agentprocess.Hold(t.Context(), nil, agentprocess.Spec{Socket: socket, Name: "/bin/sh", Args: []string{"-c", "sleep 60"}, Dir: holds})
	if err != nil {
		t.Fatal(err)
	}
	// Left between turns, as a turn that ended leaves it.
	h.Release()
	if err := a.StopResting(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := agentprocess.Attach(t.Context(), socket); !errors.Is(err, agentprocess.ErrNotHeld) {
		t.Fatalf("a resting pi outlived stop-resting: %v", err)
	}
}
