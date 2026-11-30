package claude

import (
	"errors"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app"
)

// alive says session id's process is still there.
func aliveProc(a *Agent, id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	cur := a.procs[id]
	return cur != nil && cur.proc != nil && cur.proc.alive()
}

// A turn that finds an earlier Node's Claude Code itself, with no Node
// having taken it on first, treats it as one taken on: one asking another
// model is refused rather than ending it, and one that can run on it does,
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
	other.Model = "another"
	if err := next.Turn(ctx(t), other, app.Prompt{Text: "hi"}, &recorder{h: h}); !errors.Is(err, errCarriesWork) {
		t.Fatalf("with another model: %v", err)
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
// replaced by the next turn asking another model.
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
	other.Model = "another"
	if err := next.Turn(ctx(t), other, app.Prompt{Text: "hi"}, &recorder{h: h}); !errors.Is(err, errCarriesWork) {
		t.Fatalf("with another model: %v", err)
	}
	if !aliveProc(next, sid) {
		t.Fatal("ended what it carried")
	}
}

// Room is never made by ending a process whose work is not known done:
// the turn needing it fails, and the process goes on.
func TestNoRoomIsMadeFromWorkNotKnownDone(t *testing.T) {
	defer func(n int) { maxProcesses = n }(maxProcesses)
	maxProcesses = 1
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
