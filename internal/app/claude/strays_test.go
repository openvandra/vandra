//go:build darwin || linux || windows

package claude

import (
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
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
	h.stops()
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
	thaw(t, holder)
	h.takenOn(pid)
	if _, err := h.turn(ctx(t), "again"); err != nil {
		t.Fatal(err)
	}
	if n := h.launches(); n != 1 {
		t.Fatalf("launched %d times", n)
	}
}

// takenOn waits for h's Node to have the Claude Code pid as its session's.
func (h *harness) takenOn(pid int) {
	h.t.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if p := h.running(sid); p != nil && p.h.Pid == pid && p.alive() {
			return
		}
		if time.Now().After(end) {
			h.t.Fatal("never taken on")
		}
	}
}

// saidStuck has every holder said to be stuck, besides those that are.
var saidStuck atomic.Bool

// beforeListing is told the socket of one about to be listed, or tried
// again.
var beforeListing atomic.Pointer[func(socket string)]

func init() {
	stuckOn = func(socket string) bool {
		if f := beforeListing.Load(); f != nil {
			(*f)(socket)
		}
		return saidStuck.Load() || agentprocess.Stuck(socket)
	}
}

// While a try at a holder has not come back the Node makes no other by
// itself, leaving those there are to the user; and goes on once it has.
func TestAStuckHolderIsNotTriedAgainByItself(t *testing.T) {
	straysAt(t, 50*time.Millisecond, 400)
	h := heldHarness(t)
	saidStuck.Store(true)
	defer saidStuck.Store(false)
	pid, holder := leftWedged(t, h)
	if h.running(sid) != nil {
		t.Fatal("answered though stopped")
	}
	if h.listed(sid) {
		t.Fatal("asked who serves it")
	}
	thaw(t, holder)
	time.Sleep(500 * time.Millisecond)
	if h.running(sid) != nil {
		t.Fatal("tried again")
	}
	saidStuck.Store(false)
	h.takenOn(pid)
}

// One that could not be listed for being stuck is once that is over.
func TestAStuckHolderIsListedOnceItCanBe(t *testing.T) {
	straysAt(t, 50*time.Millisecond, 400)
	h := heldHarness(t)
	saidStuck.Store(true)
	defer saidStuck.Store(false)
	leftWedged(t, h)
	saidStuck.Store(false)
	for end := time.Now().Add(20 * time.Second); !h.listed(sid); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("never listed")
		}
	}
}

// Stopping one that is stuck goes straight to ending it: attaching first
// would cost the user a try and half a minute.
func TestStopEndsAStuckHolderAtOnce(t *testing.T) {
	defer func(d time.Duration) { leftoverTimeout = d }(leftoverTimeout)
	leftoverTimeout = time.Hour
	straysAt(t, time.Hour, 0)
	h := heldHarness(t)
	pid, _ := leftWedged(t, h)
	saidStuck.Store(true)
	defer saidStuck.Store(false)
	h.stops()
	h.gone(pid)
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
