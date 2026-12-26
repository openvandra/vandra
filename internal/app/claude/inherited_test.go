package claude

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

// alive says session id's process is still there.
func aliveProc(a *Agent, id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	cur := a.procs[id]
	return cur != nil && cur.proc != nil && cur.proc.alive()
}

// A process carrying work from an earlier Node switches to a model and
// effort picked since, going on in the same process rather than refusing
// the turn.
func TestAnInheritedProcessSwitchesToAModelPickedSince(t *testing.T) {
	retireAt(t, time.Hour, time.Hour)
	h := heldHarness(t)
	h.agent.PruneAround(known(true))
	if _, err := h.turn(ctx(t), "hello"); err != nil {
		t.Fatal(err)
	}
	h.agent.Detach()
	next := h.nextNode()
	next.PruneAround(func(string) (bool, bool) { return false, false })
	other := h.ref
	other.Model, other.Effort = "another", "high"
	// Taken on as Woken does when a Node starts.
	next.adoptResting(ctx(t))
	if !aliveProc(next, sid) {
		t.Fatal("the resting process was not taken on")
	}
	if held, err := next.Held(ctx(t), other); err != nil || held {
		t.Fatalf("a switchable model held: %v %v", held, err)
	}
	if err := next.Turn(ctx(t), other, app.Prompt{Text: "hi"}, &recorder{h: h}); err != nil {
		t.Fatal(err)
	}
	if n := h.launches(); n != 1 {
		t.Fatalf("launched %d times", n)
	}
	next.mu.Lock()
	runs, effort := next.procs[sid].proc.model, next.procs[sid].proc.effort
	next.mu.Unlock()
	if runs != "another" || effort != "high" {
		t.Fatalf("runs %q at %q", runs, effort)
	}
}

// A carried process whose model switched but whose effort Claude Code
// refused is known to run the model it switched to, not the one before.
func TestAnInheritedProcessKnowsAModelSwitchedBeforeARefusedEffort(t *testing.T) {
	retireAt(t, time.Hour, time.Hour)
	h := heldHarness(t)
	h.agent.PruneAround(known(true))
	if _, err := h.turn(ctx(t), "hello"); err != nil {
		t.Fatal(err)
	}
	h.agent.Detach()
	next := h.nextNode()
	next.PruneAround(func(string) (bool, bool) { return false, false })
	other := h.ref
	other.Model, other.Effort = "another", "refused"
	if err := next.Turn(ctx(t), other, app.Prompt{Text: "hi"}, &recorder{h: h}); !errors.Is(err, errCarriesWork) {
		t.Fatalf("with a refused effort: %v", err)
	}
	next.mu.Lock()
	runs, effort := next.procs[sid].proc.model, next.procs[sid].proc.effort
	next.mu.Unlock()
	if runs != "another" || effort == "refused" {
		t.Fatalf("runs %q at %q", runs, effort)
	}
}

// An idle holder can be found by a message with other settings even
// before the Node knows its task state. Once that state is known, it retires
// without needing another turn on the old settings.
func TestAnIdleInheritedProcessAllowsReplacementSettings(t *testing.T) {
	retireAt(t, 5*time.Millisecond, 30*time.Millisecond)
	h := heldHarness(t)
	h.agent.PruneAround(known(true))
	if _, err := h.turn(ctx(t), "hello"); err != nil {
		t.Fatal(err)
	}
	h.agent.Detach()
	next := h.nextNode()
	var read atomic.Bool
	next.PruneAround(func(string) (bool, bool) { return false, read.Load() })
	settled := make(chan string, 4)
	next.Settles(func(id string) { settled <- id })
	other := h.ref
	other.ClaudeAutoMemory = "off"
	if err := next.Turn(ctx(t), other, app.Prompt{Text: "hi"}, &recorder{h: h}); !errors.Is(err, errCarriesWork) {
		t.Fatalf("before tasks are known: %v", err)
	}
	// Taken on now, as Woken takes on those resting when a Node starts.
	if held, err := next.Held(ctx(t), other); err != nil || !held {
		t.Fatalf("other memory settings not held: %v %v", held, err)
	}
	if held, _ := next.Held(ctx(t), h.ref); held {
		t.Fatal("its own settings held")
	}
	next.mu.Lock()
	cur := next.procs[sid]
	idle := cur.doneSince.IsZero() && cur.proc.caughtUpNow() && !cur.proc.isAwake() && !cur.proc.isOutstanding()
	next.mu.Unlock()
	if !idle {
		t.Fatal("idle replay did not catch up with task state still unknown")
	}
	read.Store(true)
	deadline := time.Now().Add(5 * time.Second)
	for aliveProc(next, sid) {
		if time.Now().After(deadline) {
			t.Fatal("idle process never retired after its tasks were known done")
		}
		time.Sleep(time.Millisecond)
	}
	select {
	case id := <-settled:
		if id != sid {
			t.Fatalf("settled %q", id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("retiring the earlier work told no one")
	}
	if held, _ := next.Held(ctx(t), other); held {
		t.Fatal("settled work still holds")
	}
	if err := next.Turn(ctx(t), other, app.Prompt{Text: "hi"}, &recorder{h: h}); err != nil {
		t.Fatal(err)
	}
	if n := h.launches(); n != 2 {
		t.Fatalf("launched %d times", n)
	}
}

// Stopping explicitly ends carried work without needing the old provider,
// including when its background tasks cannot be confirmed done.
func TestAnInheritedProcessCanBeStoppedToReplaceAnUnavailableProvider(t *testing.T) {
	retireAt(t, time.Hour, time.Hour)
	h := heldHarness(t)
	h.agent.PruneAround(known(true))
	if _, err := h.turn(ctx(t), "hello"); err != nil {
		t.Fatal(err)
	}
	h.agent.mu.Lock()
	p := h.agent.procs[sid].proc
	p.provider = "removed"
	p.keep()
	h.agent.mu.Unlock()
	h.agent.Detach()
	next := h.nextNode()
	next.PruneAround(func(string) (bool, bool) { return false, false })
	settled := make(chan string, 4)
	next.Settles(func(id string) { settled <- id })
	if err := next.Turn(ctx(t), h.ref, app.Prompt{Text: "hi"}, &recorder{h: h}); !errors.Is(err, errCarriesWork) {
		t.Fatalf("with another provider: %v", err)
	}
	if running, _ := next.Processes(ctx(t)); running[sid].Provider != "removed" || !running[sid].Carries {
		t.Fatalf("does not say what it runs with: %+v", running[sid])
	}
	if err := next.StopSession(ctx(t), h.ref); err != nil {
		t.Fatal(err)
	}
	if len(settled) != 1 || <-settled != sid {
		t.Fatal("stopping the earlier work told no one")
	}
	if h.held() {
		t.Fatal("stopped process still held")
	}
	if err := next.Turn(ctx(t), h.ref, app.Prompt{Text: "hi"}, &recorder{h: h}); err != nil {
		t.Fatal(err)
	}
	if n := h.launches(); n != 2 {
		t.Fatalf("launched %d times", n)
	}
}

// A turn that finds an earlier Node's Claude Code itself, with no Node
// having taken it on first, treats it as one taken on: one asking another
// memory setting is refused rather than ending it, and one that can run on it does,
// though its program has changed since.
func TestATurnFindingALeftoverKeepsItsWork(t *testing.T) {
	retireAt(t, time.Hour, time.Hour)
	h := heldHarness(t)
	h.agent.PruneAround(known(true))
	if _, err := h.turn(ctx(t), "hello"); err != nil {
		t.Fatal(err)
	}
	h.agent.Detach()
	next := h.nextNode()
	next.PruneAround(func(string) (bool, bool) { return false, false })
	h.agent = next
	other := h.ref
	other.ClaudeAutoMemory = "off"
	if err := next.Turn(ctx(t), other, app.Prompt{Text: "hi"}, &recorder{h: h}); !errors.Is(err, errCarriesWork) {
		t.Fatalf("with other memory settings: %v", err)
	}
	if !aliveProc(next, sid) {
		t.Fatal("ended what it carried")
	}
	next.mu.Lock()
	next.procs[sid].proc.installed = "an earlier program"
	next.mu.Unlock()
	if _, err := h.turn(ctx(t), "again"); err != nil {
		t.Fatal(err)
	}
	if n := h.launches(); n != 1 {
		t.Fatalf("launched %d times", n)
	}
}

// A turn followed again after the Node restarted ran on an earlier Node's
// Claude Code: once it ends, that one is kept as any taken on, not
// replaced by the next turn asking other memory settings.
func TestAReattachedProcessIsKeptAsTakenOn(t *testing.T) {
	retireAt(t, time.Hour, time.Hour)
	h := heldHarness(t)
	h.detachDuring("linger", h.logged("lingering"))
	next := h.nextNode()
	next.PruneAround(func(string) (bool, bool) { return false, false })
	if err := next.Reattach(ctx(t), h.ref, &recorder{h: h}); err != nil {
		t.Fatal(err)
	}
	h.agent = next
	other := h.ref
	other.ClaudeAutoMemory = "off"
	if err := next.Turn(ctx(t), other, app.Prompt{Text: "hi"}, &recorder{h: h}); !errors.Is(err, errCarriesWork) {
		t.Fatalf("with other memory settings: %v", err)
	}
	if !aliveProc(next, sid) {
		t.Fatal("ended what it carried")
	}
}

// Room is never made by ending a process whose work is not known done:
// the turn needing it fails, and the process goes on.
func TestNoRoomIsMadeFromWorkNotKnownDone(t *testing.T) {
	defer func(n, w int) { maxProcesses, maxWorking = n, w }(maxProcesses, maxWorking)
	maxProcesses, maxWorking = 1, 1
	retireAt(t, time.Hour, time.Hour)
	h := heldHarness(t)
	h.agent.PruneAround(func(string) (bool, bool) { return false, false })
	if _, err := h.turn(ctx(t), "hello"); err != nil {
		t.Fatal(err)
	}
	if err := <-h.turnOn(ctx(t), otherSid, "hello"); !errors.Is(err, errNoRoom) {
		t.Fatalf("ended with %v", err)
	}
	if !aliveProc(h.agent, sid) {
		t.Fatal("ended to make room")
	}
}

// Past the processes kept, a turn still starts while every one may be
// working, up to the bound on those working; none is ended for it.
func TestTurnsStartPastTheKeptWhileAllMayWork(t *testing.T) {
	defer func(n, w int) { maxProcesses, maxWorking = n, w }(maxProcesses, maxWorking)
	maxProcesses, maxWorking = 1, 2
	retireAt(t, time.Hour, time.Hour)
	h := heldHarness(t)
	h.agent.PruneAround(func(string) (bool, bool) { return false, false })
	if _, err := h.turn(ctx(t), "hello"); err != nil {
		t.Fatal(err)
	}
	if err := <-h.turnOn(ctx(t), otherSid, "hello"); err != nil {
		t.Fatal(err)
	}
	if err := <-h.turnOn(ctx(t), thirdSid, "hello"); !errors.Is(err, errNoRoom) {
		t.Fatalf("ended with %v", err)
	}
	if !aliveProc(h.agent, sid) || !aliveProc(h.agent, otherSid) {
		t.Fatal("ended to make room")
	}
}

// Whether sessions have tasks is never asked as a turn starts: a Node
// slow to answer holds up no turn.
func TestATurnDoesNotWaitOnTaskState(t *testing.T) {
	retireAt(t, time.Hour, time.Hour)
	h := heldHarness(t)
	h.agent.PruneAround(known(true))
	if _, err := h.turn(ctx(t), "hello"); err != nil {
		t.Fatal(err)
	}
	h.agent.Detach()
	next := h.nextNode()
	next.PruneAround(func(string) (bool, bool) {
		time.Sleep(2 * time.Second)
		return false, false
	})
	next.Woken(func(string) {})
	h.agent = next
	began := time.Now()
	for _, prompt := range []string{"one", "two"} {
		if _, err := h.turn(ctx(t), prompt); err != nil {
			t.Fatal(err)
		}
	}
	if d := time.Since(began); d > 1500*time.Millisecond {
		t.Fatalf("two turns took %v", d)
	}
}

// A follower that fails on a turn's earlier output after its result has
// been routed sees the turn ended: it is not taken as given up on, so the
// follower rests the process as after any turn, rather than leave that to
// an end already taken, which would leave it never at rest.
func TestAFollowerFailingAsTheTurnEndsRestsIt(t *testing.T) {
	p := &process{done: make(chan struct{}), inherited: true, inTurn: true}
	var outstanding bool
	endedLooked = func() {
		p.failed()
		outstanding = p.isOutstanding()
	}
	defer func() { endedLooked = nil }()
	p.ended()
	if outstanding {
		t.Fatal("taken as given up on after its end was taken, so that its follower does not rest it")
	}
	if p.isOutstanding() {
		t.Fatal("still outstanding once ended")
	}
}

// An earlier Node named a process's provider without its URL or key file:
// a turn on that provider still runs on the process carrying work, and
// only one on another provider is refused.
func TestACarriedProcessKeepsAProviderNamedTheEarlierWay(t *testing.T) {
	retireAt(t, time.Hour, time.Hour)
	h := heldHarness(t)
	h.agent.PruneAround(known(true))
	if _, err := h.turn(ctx(t), "hello"); err != nil {
		t.Fatal(err)
	}
	h.agent.Detach()
	next := h.nextNode()
	next.PruneAround(func(string) (bool, bool) { return false, false })
	h.agent = next
	other := h.ref
	other.Provider = &app.Provider{ID: "elsewhere", BaseURL: "http://127.0.0.1:1", SecretFile: "/nonexistent/elsewhere"}
	if err := next.Turn(ctx(t), other, app.Prompt{Text: "hi"}, &recorder{h: h}); !errors.Is(err, errCarriesWork) {
		t.Fatalf("with another provider: %v", err)
	}
	next.mu.Lock()
	next.procs[sid].proc.provider = "saved"
	next.mu.Unlock()
	h.ref.Provider = &app.Provider{ID: "saved", BaseURL: "http://127.0.0.1:1", SecretFile: "/nonexistent/saved"}
	if _, err := h.turn(ctx(t), "again"); err != nil {
		t.Fatal(err)
	}
	if n := h.launches(); n != 1 {
		t.Fatalf("launched %d times", n)
	}
}
