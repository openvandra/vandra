//go:build darwin || linux

package claude

import (
	"context"
	"os"
	"syscall"
	"testing"
	"time"
)

// leftWedged has h's session left with work by an earlier Node, its holder
// answering nothing, and the next Node, now h's, told of what was left. It
// gives the ids of Claude Code and of its holder.
func leftWedged(t *testing.T, h *harness) (pid, holder int) {
	t.Helper()
	h.agent.Holder = []string{os.Args[0], "agent-hold"}
	h.agent.PruneAround(known(true))
	if _, err := h.turn(ctx(t), "hello"); err != nil {
		t.Fatal(err)
	}
	pid = h.running(sid).h.Pid
	h.agent.Detach()
	next := h.nextNode()
	next.Holder = h.agent.Holder
	next.PruneAround(known(true))
	h.agent = next
	holder = wedge(t, pid)
	next.Woken(func(string) {})
	return pid, holder
}

func straysAt(t *testing.T, every time.Duration, tries int) {
	e, n := strayEvery, strayTries
	strayEvery, strayTries = every, tries
	t.Cleanup(func() { strayEvery, strayTries = e, n })
}

func (h *harness) listed(id string) bool {
	h.t.Helper()
	got, err := h.agent.Processes(ctx(h.t))
	if err != nil {
		h.t.Fatal(err)
	}
	_, ok := got[id]
	return ok
}

// A Claude Code the next Node cannot take on, its holder answering
// nothing, is still listed as its session's, and can be stopped.
func TestAClaudeCodeNotTakenOnIsListedAndStopped(t *testing.T) {
	defer func(d time.Duration) { leftoverTimeout = d }(leftoverTimeout)
	leftoverTimeout = time.Second
	straysAt(t, time.Hour, 0)
	h := heldHarness(t)
	pid, _ := leftWedged(t, h)
	if !h.listed(sid) {
		t.Fatal("runs on unlisted")
	}
	if err := h.agent.StopSession(context.Background(), h.ref); err != nil {
		t.Fatal(err)
	}
	h.gone(pid)
	if h.listed(sid) {
		t.Fatal("still listed once stopped")
	}
	if _, err := h.turn(ctx(t), "again"); err != nil {
		t.Fatal(err)
	}
}

// One whose holder answers after all is taken on then.
func TestAClaudeCodeThatAnswersLateIsTakenOn(t *testing.T) {
	straysAt(t, 50*time.Millisecond, 200)
	h := heldHarness(t)
	pid, holder := leftWedged(t, h)
	if err := syscall.Kill(holder, syscall.SIGCONT); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if p := h.running(sid); p != nil && p.h.Pid == pid && p.alive() {
			break
		}
		if time.Now().After(end) {
			t.Fatal("never taken on")
		}
	}
	if _, err := h.turn(ctx(t), "again"); err != nil {
		t.Fatal(err)
	}
	if n := h.launches(); n != 1 {
		t.Fatalf("launched %d times", n)
	}
}

// What an earlier Node left is taken on though more run than may: left
// out, one would run on unseen.
func TestEarlierProcessesAreTakenOnPastTheCap(t *testing.T) {
	retireAt(t, time.Hour, time.Hour)
	h := heldHarness(t)
	h.agent.PruneAround(known(true))
	for _, id := range []string{sid, otherSid} {
		if err := <-h.turnOn(ctx(t), id, "hello"); err != nil {
			t.Fatal(err)
		}
	}
	h.agent.Detach()
	defer func(n int) { maxWorking = n }(maxWorking)
	maxWorking = 1
	next := h.nextNode()
	next.PruneAround(known(true))
	next.Woken(func(string) {})
	if n := processes(next); n != 2 {
		t.Fatalf("took on %d of 2", n)
	}
}
