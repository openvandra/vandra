//go:build darwin || linux || windows

package agentprocess

import (
	"context"
	"errors"
	"os"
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
		end(agent)
		end(holder)
		h.Release()
	})
	freeze(t, holder)
	return h, spec
}

func notHeld(t *testing.T, spec Spec) {
	t.Helper()
	if _, err := Attach(context.Background(), spec.Socket); !errors.Is(err, ErrNotHeld) {
		t.Fatalf("the socket is still taken: %v", err)
	}
}

// stay has both go on for long enough to see one that was ended go.
func stay(t *testing.T, agent, holder identity) {
	t.Helper()
	for end := time.Now().Add(500 * time.Millisecond); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if !agent.running() || !holder.running() {
			t.Fatalf("goes on: the agent %v, its holder %v", agent.running(), holder.running())
		}
	}
}

func TestForceEndsAWedgedHolderAndItsAgent(t *testing.T) {
	h, spec := wedgedHolder(t)
	bounded(t, "ending", func() {
		if err := h.Force(); err != nil {
			t.Error(err)
		}
	})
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
	bounded(t, "letting go", h.Release)
	endsOn(t, h, spec)
}

// endsOn has h's agent and holder ended by what the system says of socket.
func endsOn(t *testing.T, h *Held, spec Spec) {
	t.Helper()
	bounded(t, "ending", func() {
		if err := ForceSocket(context.Background(), spec.Socket); err != nil {
			t.Error(err)
		}
	})
	if h.agent.running() || h.holder.running() {
		t.Fatal("something still runs")
	}
	notHeld(t, spec)
}

// A holder whose agent has ended is ended like any other: wedged, it has
// not taken note, and on some systems the agent can no longer be signaled.
func TestForceSocketEndsAHolderWhoseAgentHasEnded(t *testing.T) {
	h, spec := wedgedHolder(t)
	h.Release()
	end(h.agent.pid)
	if !goes(h.agent) {
		t.Fatal("the agent goes on")
	}
	endsOn(t, h, spec)
}

// What a holder runs is told by its id, which another process may have
// been given since.
func TestAgentsAreNotThoseOfAnotherWithTheHoldersID(t *testing.T) {
	h, _ := wedgedHolder(t)
	if got, err := agentsOf(context.Background(), h.holder); err != nil || len(got) != 1 || got[0] != h.agent {
		t.Fatalf("runs %v, %v, want %v", got, err, h.agent)
	}
	earlier := h.holder
	earlier.started--
	if got, err := agentsOf(context.Background(), earlier); err == nil || len(got) != 0 {
		t.Fatalf("runs %v, %v", got, err)
	}
}

// A process given the agent's id after it ended is not the agent. Where the
// agent would go on without its holder, that is left too, to be tried again.
func TestForceEndsNoProcessItCannotTellToBeTheAgent(t *testing.T) {
	for name, started := range map[string]func(uint64) uint64{
		"another's start": func(at uint64) uint64 { return at + 1 },
		"start not known": func(uint64) uint64 { return 0 },
	} {
		t.Run(name, func(t *testing.T) {
			h, spec := wedgedHolder(t)
			real := h.agent
			h.agent.started = started(h.agent.started)
			if h.Force() == nil {
				t.Fatal("said to have ended")
			}
			if holderTakesAgent {
				return
			}
			stay(t, real, h.holder)
			h.agent = real
			if err := h.Force(); err != nil {
				t.Fatal(err)
			}
			notHeld(t, spec)
		})
	}
}
