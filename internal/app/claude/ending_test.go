package claude

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

const thirdSid = "thirdaaaaaaaaaaaaaaaaaaaaa"

// holdEnding holds each process being ended until the returned release
// is called, telling reached its session as it begins.
func holdEnding(t *testing.T) (reached <-chan string, release func()) {
	r, gate := make(chan string, 8), make(chan struct{})
	finishing = func(id string) {
		r <- id
		<-gate
	}
	t.Cleanup(func() { finishing = nil })
	var released bool
	return r, func() {
		if !released {
			released = true
			close(gate)
		}
	}
}

// turnOn runs a turn of session id in the background.
func (h *harness) turnOn(c context.Context, id, prompt string) <-chan error {
	done := make(chan error, 1)
	go func() {
		done <- h.agent.Turn(c, app.SessionRef{ID: id, Cwd: h.ref.Cwd}, app.Prompt{Text: prompt}, &recorder{h: h})
	}()
	return done
}

// waiting says the turn has not ended within a while.
func waiting(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		t.Fatalf("ended while the process was being ended: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
}

// A turn starting while StopResting ends its session's Claude Code waits
// for it to have ended, then starts its own.
func TestATurnWaitsForStopRestingToEndItsProcess(t *testing.T) {
	h := heldHarness(t)
	if _, err := h.turn(ctx(t), "hello"); err != nil {
		t.Fatal(err)
	}
	reached, release := holdEnding(t)
	defer release()
	stopped := make(chan error, 1)
	go func() { stopped <- h.agent.StopResting(context.Background()) }()
	<-reached
	done := h.turnOn(ctx(t), sid, "again")
	waiting(t, done)
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	if n := h.launches(); n != 2 {
		t.Fatalf("launched %d times", n)
	}
}

// A turn of a session whose Claude Code is being evicted for another's
// waits for it to have ended, then starts its own, making room in turn.
func TestATurnWaitsForItsEvictedProcess(t *testing.T) {
	defer func(n int) { maxProcesses = n }(maxProcesses)
	maxProcesses = 2
	retireAt(t, 5*time.Millisecond, 0)
	h := heldHarness(t)
	h.agent.PruneAround(known(false))
	for _, id := range []string{sid, otherSid} {
		if err := <-h.turnOn(ctx(t), id, "background-shell"); err != nil {
			t.Fatal(err)
		}
		knownDone(t, h.agent, id)
	}
	if _, run := h.agent.commandRun(h.ref, "job"); run != "run2" {
		t.Fatalf("before eviction, got run %q", run)
	}
	for _, id := range []string{sid, otherSid} {
		h.agent.procs[id].proc.setTasks(false)
	}
	reached, release := holdEnding(t)
	defer release()
	third := h.turnOn(ctx(t), thirdSid, "hello")
	if id := <-reached; id != sid {
		t.Fatalf("evicted %q, not the longest at rest", id)
	}
	if err := h.agent.StopCommand(ctx(t), h.ref, "job", "run2"); err == nil {
		t.Fatal("stopped a command on an evicted process")
	}
	first := h.turnOn(ctx(t), sid, "again")
	waiting(t, first)
	release()
	if err := <-third; err != nil {
		t.Fatal(err)
	}
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if n := h.launches(); n != 4 {
		t.Fatalf("launched %d times", n)
	}
}

// A turn given up while it waits for a process being ended returns at
// once, and leaves the session free for the next.
func TestATurnWaitingForAnEndingProcessCanBeCancelled(t *testing.T) {
	h := heldHarness(t)
	if _, err := h.turn(ctx(t), "hello"); err != nil {
		t.Fatal(err)
	}
	reached, release := holdEnding(t)
	defer release()
	go func() { _ = h.agent.StopResting(context.Background()) }()
	<-reached
	c, cancel := context.WithCancel(ctx(t))
	done := h.turnOn(c, sid, "again")
	waiting(t, done)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("ended with %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("still waiting once given up")
	}
	release()
	if _, err := h.turn(ctx(t), "after"); err != nil {
		t.Fatal(err)
	}
}
