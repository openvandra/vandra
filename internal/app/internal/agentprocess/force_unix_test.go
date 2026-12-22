//go:build darwin || linux

package agentprocess

import (
	"context"
	"errors"
	"os"
	"syscall"
	"testing"
	"time"
)

// wedgedHolder holds an echo by a process of its own, stopped where it is:
// it takes connections, as the system does that for it, and does nothing.
func wedgedHolder(t *testing.T) (*Held, Spec) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("VANDRA_HOLD_HELPER", "holder")
	spec := echoSpec(t)
	h, err := Hold(context.Background(), []string{exe, "-test.run=^$"}, spec)
	if err != nil {
		t.Fatal(err)
	}
	if h.holder.pid == 0 || h.holder.pid == os.Getpid() || h.holder.started == 0 || h.agent.started == 0 {
		t.Fatalf("holder %+v, agent %+v", h.holder, h.agent)
	}
	agent, holder := h.agent.pid, h.holder.pid
	t.Cleanup(func() {
		_ = syscall.Kill(-agent, syscall.SIGKILL)
		_ = syscall.Kill(holder, syscall.SIGKILL)
		h.Release()
	})
	if err := syscall.Kill(holder, syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	return h, spec
}

func notHeld(t *testing.T, spec Spec) {
	t.Helper()
	if _, err := Attach(context.Background(), spec.Socket); !errors.Is(err, ErrNotHeld) {
		t.Fatalf("the socket is still taken: %v", err)
	}
}

func TestForceEndsAWedgedHolderAndItsAgent(t *testing.T) {
	h, spec := wedgedHolder(t)
	if err := h.Force(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-h.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("never known to have ended")
	}
	if h.agent.running() || h.holder.running() {
		t.Fatal("something still runs")
	}
	notHeld(t, spec)
}

func TestForceSocketEndsAHolderThatSaysNothing(t *testing.T) {
	h, spec := wedgedHolder(t)
	h.Release()
	if err := ForceSocket(context.Background(), spec.Socket); err != nil {
		t.Fatal(err)
	}
	if h.agent.running() || h.holder.running() {
		t.Fatal("something still runs")
	}
	notHeld(t, spec)
}

// A process given the agent's id after it ended is not the agent.
func TestForceEndsNoProcessItCannotTellToBeTheAgent(t *testing.T) {
	for name, started := range map[string]func(uint64) uint64{
		"another's start": func(at uint64) uint64 { return at + 1 },
		"start not known": func(uint64) uint64 { return 0 },
	} {
		t.Run(name, func(t *testing.T) {
			h, _ := wedgedHolder(t)
			real := h.agent
			h.agent.started = started(h.agent.started)
			if h.Force() == nil {
				t.Fatal("said to have ended")
			}
			if !real.running() {
				t.Fatal("ended a process not known to be the agent")
			}
		})
	}
}
