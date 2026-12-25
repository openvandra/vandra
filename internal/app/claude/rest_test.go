package claude

import (
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
)

// known is a Node's answer that every session has background tasks
// running, or none, having read their transcripts.
func known(tasked bool) func(string) (bool, bool) {
	return func(string) (bool, bool) { return tasked, true }
}

// retireAt has the retire loop look every every, and count a Claude Code
// quiet for quiet as having no work of its own, for t.
func retireAt(t *testing.T, every, quiet time.Duration) {
	e, q := retireEvery, retireQuiet
	retireEvery, retireQuiet = every, quiet
	t.Cleanup(func() { retireEvery, retireQuiet = e, q })
}

// launches counts the Claude Codes started for h.
func (h *harness) launches() int {
	return strings.Count(strings.Join(h.logLines(), "\n"), "--input-format")
}

// A Node stopping for a while leaves Claude Code between turns running
// while it has background tasks: the next takes it on, is told of the
// turn it begins on its own as they end, and follows it; once its work is
// done it goes, and the next turn starts one of the new Node's.
func TestTheNextNodeTakesOnClaudeCodeWithWorkThenRetiresIt(t *testing.T) {
	retireAt(t, 20*time.Millisecond, 0)
	h := heldHarness(t)
	h.agent.PruneAround(known(true))
	if _, err := h.turn(ctx(t), "wake"); err != nil {
		t.Fatal(err)
	}
	h.agent.Detach()
	next := h.nextNode()
	var tasked atomic.Bool
	tasked.Store(true)
	next.PruneAround(func(string) (bool, bool) { return tasked.Load(), true })
	woke := make(chan string, 8)
	next.Woken(func(id string) { woke <- id })
	select {
	case id := <-woke:
		if id != sid {
			t.Fatalf("woke %q", id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("not told of the turn Claude Code began")
	}
	r := &recorder{h: h}
	if err := next.FollowWoken(ctx(t), h.ref, r); err != nil {
		t.Fatal(err)
	}
	if !replied(r.got, "news") {
		t.Fatalf("followed %q", r.got)
	}
	time.Sleep(5 * retireEvery)
	if processes(next) != 1 {
		t.Fatal("retired while its tasks ran")
	}
	tasked.Store(false)
	deadline := time.Now().Add(5 * time.Second)
	for processes(next) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("kept once its work was done")
		}
		time.Sleep(retireEvery)
	}
	if err := next.Turn(ctx(t), h.ref, app.Prompt{Text: "hello"}, &recorder{h: h}); err != nil {
		t.Fatal(err)
	}
	if n := h.launches(); n != 2 {
		t.Fatalf("launched %d times", n)
	}
}

// Right after a Node starts, before it has read a session's transcript,
// whether its tasks still run is not known: the Claude Code an earlier
// Node left with work is kept, taken on whether woken or by a turn, and
// carries the next turn; once the Node knows its work is done it goes.
func TestTheNextNodeKeepsWorkWhileItsTasksAreNotKnown(t *testing.T) {
	retireAt(t, 10*time.Millisecond, 0)
	for _, woken := range []bool{true, false} {
		t.Run(map[bool]string{true: "woken", false: "turn"}[woken], func(t *testing.T) {
			h := heldHarness(t)
			h.agent.PruneAround(known(true))
			if _, err := h.turn(ctx(t), "hello"); err != nil {
				t.Fatal(err)
			}
			h.agent.Detach()
			next := h.nextNode()
			var read atomic.Bool
			next.PruneAround(func(string) (bool, bool) { return false, read.Load() })
			if woken {
				next.Woken(func(string) {})
				time.Sleep(10 * retireEvery)
				if processes(next) != 1 {
					t.Fatal("retired before its tasks were known")
				}
			}
			if err := next.Turn(ctx(t), h.ref, app.Prompt{Text: "again"}, &recorder{h: h}); err != nil {
				t.Fatal(err)
			}
			if n := h.launches(); n != 1 {
				t.Fatalf("launched %d times: the work was ended", n)
			}
			read.Store(true)
			deadline := time.Now().Add(5 * time.Second)
			for processes(next) != 0 {
				if time.Now().After(deadline) {
					t.Fatal("kept once its work was known done")
				}
				time.Sleep(retireEvery)
			}
		})
	}
}

// A turn starting as the Claude Code it would take is retired never runs
// on one being ended: it waits for it to end, then starts its own.
func TestATurnNeverRunsOnAClaudeCodeBeingRetired(t *testing.T) {
	retireAt(t, time.Millisecond, 0)
	h := heldHarness(t)
	for i := range 8 {
		h.agent.PruneAround(known(true))
		if _, err := h.turn(ctx(t), "hello"); err != nil {
			t.Fatalf("round %d: %v", i, err)
		}
		h.agent.Detach()
		next := h.nextNode()
		next.PruneAround(known(false))
		next.Woken(func(string) {})
		time.Sleep(time.Duration(i) * time.Millisecond / 2)
		h.agent = next
	}
	if _, err := h.turn(ctx(t), "last"); err != nil {
		t.Fatal(err)
	}
}

// One with nothing to do is not carried past the Node that started it:
// the next Node's turn starts its own, resuming the same transcript.
func TestDetachEndsClaudeCodeWithNothingToDo(t *testing.T) {
	retireAt(t, 5*time.Millisecond, 0)
	h := heldHarness(t)
	h.agent.PruneAround(known(false))
	if _, err := h.turn(ctx(t), "hello"); err != nil {
		t.Fatal(err)
	}
	knownDone(t, h.agent, sid)
	h.agent.Detach()
	if h.held() {
		t.Fatal("left running")
	}
	next := h.nextNode()
	next.Woken(func(string) {})
	if n := processes(next); n != 0 {
		t.Fatalf("took on %d", n)
	}
	if err := next.Turn(ctx(t), h.ref, app.Prompt{Text: "again"}, &recorder{h: h}); err != nil {
		t.Fatal(err)
	}
	if n := h.launches(); n != 2 {
		t.Fatalf("launched %d times", n)
	}
}

// One an earlier build let go of idle, with no say about its work, is
// crash lets go of h's Claude Code as a plugin that stops without
// detaching does: its holder keeps it, saying nothing of its work.
func (h *harness) crash() {
	h.t.Helper()
	h.agent.mu.Lock()
	p := h.agent.procs[sid].proc
	h.agent.procs = nil
	h.agent.mu.Unlock()
	p.detach()
}

// One a plugin left without detaching, or an earlier version left, says
// nothing of its work: the next Node keeps it while its session's tasks
// are not known, and retires it once they are known done.
func TestASurvivingHolderIsKeptUntilItsWorkIsKnownDone(t *testing.T) {
	retireAt(t, 5*time.Millisecond, 0)
	h := heldHarness(t)
	if _, err := h.turn(ctx(t), "hello"); err != nil {
		t.Fatal(err)
	}
	h.crash()
	next := h.nextNode()
	var read atomic.Bool
	next.PruneAround(func(string) (bool, bool) { return false, read.Load() })
	next.Woken(func(string) {})
	time.Sleep(20 * retireEvery)
	next.mu.Lock()
	kept := len(next.procs) == 1 && next.procs[sid] != nil && next.procs[sid].proc.alive()
	next.mu.Unlock()
	if !kept {
		t.Fatal("ended with its work not known")
	}
	read.Store(true)
	deadline := time.Now().Add(5 * time.Second)
	for processes(next) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("kept once its work was known done")
		}
		time.Sleep(retireEvery)
	}
}

// One whose tasks are known done but that woke for its own turn after
// them, as on news of the last one's end, carries a user's turn given
// before that turn is followed: the turn it began is not cut short.
func TestAUserTurnTakesInTheTurnClaudeCodeWokeFor(t *testing.T) {
	for _, woken := range []bool{true, false} {
		t.Run(map[bool]string{true: "adopted", false: "taken by the turn"}[woken], func(t *testing.T) {
			// The loop never looks: only the turn decides.
			retireAt(t, time.Hour, 0)
			h := heldHarness(t)
			h.agent.PruneAround(known(true))
			if _, err := h.turn(ctx(t), "wake"); err != nil {
				t.Fatal(err)
			}
			h.agent.Detach()
			next := h.nextNode()
			next.PruneAround(known(false))
			if woken {
				woke := make(chan string, 8)
				next.Woken(func(id string) { woke <- id })
				awaitWoke(t, woke)
			} else {
				// Woken while no Node was there.
				time.Sleep(300 * time.Millisecond)
			}
			r := &recorder{h: h}
			if err := next.Turn(ctx(t), h.ref, app.Prompt{Text: "hello"}, r); err != nil {
				t.Fatal(err)
			}
			if !replied(r.got, "news") || !replied(r.got, "hello") {
				t.Fatalf("emitted %q", r.got)
			}
			if n := h.launches(); n != 1 {
				t.Fatalf("launched %d times: the turn it woke for was cut short", n)
			}
		})
	}
}

// One stopping for good ends it.
func TestClosingEndsClaudeCodeBetweenTurns(t *testing.T) {
	h := heldHarness(t)
	h.agent.PruneAround(known(true))
	if _, err := h.turn(ctx(t), "hello"); err != nil {
		t.Fatal(err)
	}
	h.agent.Close()
	next := h.nextNode()
	next.Woken(func(string) {})
	if n := processes(next); n != 0 {
		t.Fatalf("took on %d", n)
	}
}

// held says whether a holder still runs h's session's Claude Code.
func (h *harness) held() bool {
	socket, err := h.agent.socket(sid)
	if err != nil {
		h.t.Fatal(err)
	}
	// A holder lets go of its socket shortly after its agent ends.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		held, err := agentprocess.Attach(ctx(h.t), socket)
		if errors.Is(err, agentprocess.ErrNotHeld) {
			return false
		}
		if err == nil {
			held.Release()
		}
		time.Sleep(20 * time.Millisecond)
	}
	return true
}

// knownDone waits for the retire loop to have learnt that session id has
// no background tasks.
func knownDone(t *testing.T, a *Agent, id string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		a.mu.Lock()
		cur := a.procs[id]
		done := cur != nil && !cur.doneSince.IsZero()
		a.mu.Unlock()
		if done {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("never known done")
		}
		time.Sleep(time.Millisecond)
	}
}

// The grace before a Claude Code taken on from an earlier Node is ended
// runs from when its tasks are known done, not from when it last wrote:
// one whose task ran silently for minutes is not ended the moment the
// task is seen to end, before the turn that news wakes it for is read;
// and once it wakes, it is not ended however long its tasks are done.
func TestTheGraceRunsFromWhenTasksAreKnownDone(t *testing.T) {
	retireAt(t, time.Hour, time.Minute)
	p := &process{done: make(chan struct{}), caughtUp: make(chan struct{})}
	close(p.caughtUp)
	p.heard.Store(time.Now().Add(-10 * time.Minute).UnixNano())
	a := &Agent{procs: map[string]*session{sid: {proc: p, retire: true}}}
	var none atomic.Bool
	a.PruneAround(func(string) (bool, bool) { return !none.Load(), true })
	a.retireDone()
	none.Store(true)
	a.retireDone()
	if processes(a) != 1 {
		t.Fatal("ended as soon as its tasks were known done")
	}
	a.mu.Lock()
	cur := a.procs[sid]
	cur.doneSince = time.Now().Add(-2 * retireQuiet)
	ready := settled(cur)
	p.awake = true
	woke := settled(cur)
	a.mu.Unlock()
	if !ready || woke {
		t.Fatalf("settled %t before waking, %t after", ready, woke)
	}
}

func processes(a *Agent) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.procs)
}

// A Claude Code taken on with its work not known done is the session's
// one process: a turn runs on it though the program or tools have changed
// since it started, as after an update; one asking another effort is
// refused with a reason to send it again, and neither ends it.
func TestAProcessCarryingWorkIsKeptForTheTurn(t *testing.T) {
	retireAt(t, time.Hour, time.Hour)
	h := heldHarness(t)
	h.agent.PruneAround(known(true))
	if _, err := h.turn(ctx(t), "hello"); err != nil {
		t.Fatal(err)
	}
	h.agent.Detach()
	for _, key := range []string{"SHLVL", "OLDPWD", "_", "TERM_SESSION_ID", "XPC_SERVICE_NAME"} {
		t.Setenv(key, "changed-at-restart")
	}
	next := h.nextNode()
	next.PruneAround(func(string) (bool, bool) { return false, false })
	next.Woken(func(string) {})
	next.mu.Lock()
	p := next.procs[sid].proc
	p.installed = "an earlier program"
	next.mu.Unlock()
	h.agent = next
	other := h.ref
	other.ClaudeAutoMemory = "off"
	if err := next.Turn(ctx(t), other, app.Prompt{Text: "hi"}, &recorder{h: h}); !errors.Is(err, errCarriesWork) {
		t.Fatalf("with other memory settings: %v", err)
	}
	t.Run("different environment", func(t *testing.T) {
		t.Setenv("HTTPS_PROXY", "https://changed.invalid")
		if err := next.Turn(ctx(t), h.ref, app.Prompt{Text: "hi"}, &recorder{h: h}); !errors.Is(err, errCarriesWork) {
			t.Fatalf("with changed environment: %v", err)
		}
	})
	changed := h.ref
	changed.Tools = []app.Tool{{Name: "echo", Description: "Echoes.", Schema: json.RawMessage(`{"type":"object"}`)}}
	r := &recorder{h: h}
	if err := next.Turn(ctx(t), changed, app.Prompt{Text: "again"}, r); err != nil {
		t.Fatal(err)
	}
	if !replied(r.got, "again") || !p.alive() {
		t.Fatalf("emitted %q, alive %t", r.got, p.alive())
	}
	if n := h.launches(); n != 1 {
		t.Fatalf("launched %d times", n)
	}
}
