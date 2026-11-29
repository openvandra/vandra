package claude

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/agentprocess"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// heldHarness is a harness whose holders a second Agent, as the next
// Node, finds.
func heldHarness(t *testing.T) *harness {
	h := newHarness(t)
	dir, err := os.MkdirTemp("", "vh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	h.agent.Holds = dir
	return h
}

// nextNode is the Agent of a Node started after h's stopped.
func (h *harness) nextNode() *Agent {
	a := &Agent{Command: h.agent.Command, Projects: h.agent.Projects, Holds: h.agent.Holds}
	h.t.Cleanup(a.Close)
	return a
}

// detachDuring runs prompt as a turn and stops the Node for a while once
// the turn has done what ready waits for.
func (h *harness) detachDuring(prompt string, ready func() bool) {
	h.t.Helper()
	c, stop := context.WithCancelCause(ctx(h.t))
	errc := make(chan error, 1)
	go func() {
		_, err := h.turn(c, prompt)
		errc <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for !ready() {
		if time.Now().After(deadline) {
			h.t.Fatal("the turn never got there")
		}
		time.Sleep(5 * time.Millisecond)
	}
	stop(app.ErrDetached)
	if err := <-errc; !errors.Is(err, app.ErrDetached) {
		h.t.Fatalf("the turn ended with %v", err)
	}
	h.agent.Close()
}

func (h *harness) logged(line string) func() bool {
	return func() bool { return slices.Contains(h.logLines(), line) }
}

func TestTheNextNodeAsksWhatWasLeftUnanswered(t *testing.T) {
	h := heldHarness(t)
	h.detachDuring("tool", h.askedYet)
	h.asked = nil
	h.answer = func(*apppb.Request) app.Answer { return app.Answer{Option: optionAllow} }
	r := &recorder{h: h}
	if err := h.nextNode().Reattach(ctx(t), h.ref, r); err != nil {
		t.Fatal(err)
	}
	if len(h.asked) != 1 || h.asked[0].GetPermission().GetTool() != "Bash" {
		t.Fatalf("asked %v", h.asked)
	}
	if !strings.HasPrefix(h.lastAnswer(), `answer {"behavior":"allow"`) {
		t.Fatalf("answered %s", h.lastAnswer())
	}
	if len(r.got) == 0 {
		t.Fatal("what the turn showed before was not shown again")
	}
}

// A request still waiting is kept when the turn says more than its holder
// keeps.
func TestTheNextNodeAsksWhatOutgrewTheLog(t *testing.T) {
	defer func(n int) { heldOutput = n }(heldOutput)
	heldOutput = 1024
	h := heldHarness(t)
	h.detachDuring("tool-chatty", func() bool { return h.askedYet() && h.logged("chattered")() })
	h.asked = nil
	h.answer = func(*apppb.Request) app.Answer { return app.Answer{Option: optionAllow} }
	if err := h.nextNode().Reattach(ctx(t), h.ref, &recorder{h: h}); err != nil {
		t.Fatal(err)
	}
	if len(h.asked) != 1 || h.asked[0].GetPermission().GetTool() != "Bash" {
		t.Fatalf("asked %v", h.asked)
	}
	if !strings.HasPrefix(h.lastAnswer(), `answer {"behavior":"allow"`) {
		t.Fatalf("answered %s", h.lastAnswer())
	}
}

func TestTheNextNodeDoesNotAskAgain(t *testing.T) {
	h := heldHarness(t)
	h.answer = func(*apppb.Request) app.Answer { return app.Answer{Option: optionAllow} }
	h.detachDuring("tool-hang", func() bool {
		return slices.ContainsFunc(h.logLines(), func(l string) bool { return strings.HasPrefix(l, "answer ") })
	})
	h.asked, h.answer = nil, nil
	c, cancel := context.WithCancel(ctx(t))
	errc := make(chan error, 1)
	go func() { errc <- h.nextNode().Reattach(c, h.ref, &recorder{h: h}) }()
	time.Sleep(200 * time.Millisecond)
	// The reattached turn is the user's to stop, as any other.
	cancel()
	if err := <-errc; !errors.Is(err, context.Canceled) {
		t.Fatalf("ended with %v", err)
	}
	if len(h.asked) != 0 {
		t.Fatalf("asked again: %v", h.asked)
	}
}

func TestATurnThatEndedMeanwhileEnds(t *testing.T) {
	h := heldHarness(t)
	h.detachDuring("linger", h.logged("lingering"))
	time.Sleep(500 * time.Millisecond)
	r := &recorder{h: h}
	a := h.nextNode()
	if err := a.Reattach(ctx(t), h.ref, r); err != nil {
		t.Fatal(err)
	}
	// Later turns go to the same process.
	h.agent = a
	if _, err := h.turn(ctx(t), "hello"); err != nil {
		t.Fatal(err)
	}
}

func TestNothingToReattachTo(t *testing.T) {
	h := heldHarness(t)
	if err := h.nextNode().Reattach(ctx(t), h.ref, &recorder{h: h}); !errors.Is(err, app.ErrNoTurn) {
		t.Fatalf("got %v", err)
	}
}

// recoverByAMessage has the next Node fail to follow again the turn h's
// left running, as when attaching to it fails for a moment, then the
// user's next message find its holder: the message is refused, and the
// Node told of the turn to follow. It returns the next Node's Agent, now
// h's.
func (h *harness) recoverByAMessage() *Agent {
	h.t.Helper()
	return h.recoverByAMessageKnowing(func(string) (bool, bool) { return false, false })
}

// recoverByAMessageKnowing is recoverByAMessage with the next Node saying
// of background tasks what tasked says.
func (h *harness) recoverByAMessageKnowing(tasked func(string) (bool, bool)) *Agent {
	h.t.Helper()
	next := h.nextNode()
	next.PruneAround(tasked)
	woke := make(chan string, 8)
	next.Woken(func(id string) { woke <- id })
	gone, cancel := context.WithCancel(ctx(h.t))
	cancel()
	if err := next.Reattach(gone, h.ref, &recorder{h: h}); err == nil || errors.Is(err, app.ErrNoTurn) {
		h.t.Fatalf("following again: %v", err)
	}
	h.agent = next
	if _, err := h.turn(ctx(h.t), "hello"); !errors.Is(err, errTurnRunning) {
		h.t.Fatalf("the message ended with %v", err)
	}
	awaitWoke(h.t, woke)
	return next
}

// A turn an earlier Node left running that the next could not follow
// again, as when attaching to it failed for a moment, is not ended by the
// user's next message: that message is refused with a reason to send it
// again, the turn is followed as one begun on its own and shows, and no
// other Claude Code starts beside it.
func TestATurnNotFollowedAgainIsFollowedNotEnded(t *testing.T) {
	retireAt(t, time.Hour, time.Hour)
	h := heldHarness(t)
	h.detachDuring("linger", h.logged("lingering"))
	next := h.recoverByAMessage()
	r := &recorder{h: h}
	if err := next.FollowWoken(ctx(t), h.ref, r); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(r.got, func(g string) bool { return strings.Contains(g, "partial") }) {
		t.Fatalf("followed %q", r.got)
	}
	if n := h.launches(); n != 1 {
		t.Fatalf("launched %d times", n)
	}
	// Once it has ended, the next message runs on it.
	if _, err := h.turn(ctx(t), "again"); err != nil {
		t.Fatal(err)
	}
	if n := h.launches(); n != 1 {
		t.Fatalf("launched %d times", n)
	}
}

// Held by a process of its own, as a Node runs them, Claude Code carries
// on with its turn for the next Node.
func TestAHolderOfItsOwnCarriesTheTurn(t *testing.T) {
	h := heldHarness(t)
	h.agent.Holder = []string{os.Args[0], "agent-hold"}
	h.detachDuring("tool", h.askedYet)
	h.asked = nil
	h.answer = func(*apppb.Request) app.Answer { return app.Answer{Option: optionAllow} }
	next := h.nextNode()
	next.Holder = h.agent.Holder
	if err := next.Reattach(ctx(t), h.ref, &recorder{h: h}); err != nil {
		t.Fatal(err)
	}
	if len(h.asked) != 1 {
		t.Fatalf("asked %v", h.asked)
	}
}

// The level a turn moved to on the way is the one the next Node takes
// the process at.
func TestTheNextNodeKnowsTheLevelMovedTo(t *testing.T) {
	h := heldHarness(t)
	h.detachDuring("tool", func() bool {
		if !h.askedYet() {
			return false
		}
		s := h.ref
		s.Permission = "acceptEdits"
		return h.agent.SetPermission(ctx(t), s) == nil
	})
	socket, err := h.agent.socket(h.ref.ID)
	if err != nil {
		t.Fatal(err)
	}
	held, err := agentprocess.Attach(ctx(t), socket)
	if err != nil {
		t.Fatal(err)
	}
	// Ended, as the folder it runs in cannot go while it does on Windows.
	defer func() { held.Kill(); held.Forget() }()
	if p := adopt(held); p.mode != "acceptEdits" || p.model != h.ref.Model {
		t.Fatalf("taken at %q, model %q", p.mode, p.model)
	}
}

// A Node that loses touch with its holder mid-turn says so, and follows
// the turn again to its end: Claude Code carried on meanwhile.
func TestATurnLostTrackOfIsFollowedAgain(t *testing.T) {
	h := heldHarness(t)
	h.agent.Holder = []string{os.Args[0], "agent-hold"}
	socket, err := h.agent.socket(h.ref.ID)
	if err != nil {
		t.Fatal(err)
	}
	errc := make(chan error, 1)
	go func() {
		_, err := h.turn(ctx(t), "tool")
		errc <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for !h.askedYet() {
		if time.Now().After(deadline) {
			t.Fatal("never asked")
		}
		time.Sleep(5 * time.Millisecond)
	}
	// Another takes the holder, as it lets go of a Node it took for gone.
	other, err := agentprocess.Attach(ctx(t), socket)
	if err != nil {
		t.Fatal(err)
	}
	other.Release()
	if err := <-errc; !errors.Is(err, app.ErrLostTrack) {
		t.Fatalf("the turn ended with %v", err)
	}
	h.asked = nil
	h.answer = func(*apppb.Request) app.Answer { return app.Answer{Option: optionAllow} }
	if err := h.agent.Reattach(ctx(t), h.ref, &recorder{h: h}); err != nil {
		t.Fatal(err)
	}
	if len(h.asked) != 1 {
		t.Fatalf("asked %v", h.asked)
	}
}

// A Claude Code an earlier Node left between turns with background tasks
// running is taken on by the next turn, as it runs: its work carries on,
// and none starts anew.
func TestTheNextTurnTakesOnTheProcessLeftResting(t *testing.T) {
	h := heldHarness(t)
	h.agent.Holder = []string{os.Args[0], "agent-hold"}
	h.agent.PruneAround(known(true))
	if _, err := h.turn(ctx(t), "hello"); err != nil {
		t.Fatal(err)
	}
	h.agent.Detach()
	starts := func() int { return strings.Count(strings.Join(h.logLines(), "\n"), "--input-format") }
	before := starts()
	next := h.nextNode()
	next.Holder = h.agent.Holder
	next.PruneAround(known(true))
	h.agent = next
	if _, err := h.turn(ctx(t), "hello"); err != nil {
		t.Fatal(err)
	}
	if got := starts(); got != before {
		t.Fatalf("started %d processes anew", got-before)
	}
}

// Followed after a message found it, the turn is followed as Reattach
// would: a request the earlier Node answered is not asked again.
func TestARecoveredTurnDoesNotAskAgain(t *testing.T) {
	retireAt(t, time.Hour, time.Hour)
	h := heldHarness(t)
	h.answer = func(*apppb.Request) app.Answer { return app.Answer{Option: optionAllow} }
	h.detachDuring("tool-hang", func() bool {
		return slices.ContainsFunc(h.logLines(), func(l string) bool { return strings.HasPrefix(l, "answer ") })
	})
	h.asked, h.answer = nil, nil
	next := h.recoverByAMessage()
	c, cancel := context.WithCancel(ctx(t))
	errc := make(chan error, 1)
	go func() { errc <- next.FollowWoken(c, h.ref, &recorder{h: h}) }()
	time.Sleep(200 * time.Millisecond)
	// The turn is the user's to stop, as any other.
	cancel()
	if err := <-errc; !errors.Is(err, context.Canceled) {
		t.Fatalf("ended with %v", err)
	}
	if len(h.asked) != 0 {
		t.Fatalf("asked again: %v", h.asked)
	}
}

// Followed after a message found it, a turn whose level moved on the way
// is followed at that level, not failed against the one it started at.
func TestARecoveredTurnKeepsTheLevelMovedTo(t *testing.T) {
	retireAt(t, time.Hour, time.Hour)
	h := heldHarness(t)
	h.detachDuring("tool", func() bool {
		if !h.askedYet() {
			return false
		}
		s := h.ref
		s.Permission = "acceptEdits"
		return h.agent.SetPermission(ctx(t), s) == nil
	})
	h.ref.Permission = "acceptEdits"
	h.asked = nil
	h.answer = func(*apppb.Request) app.Answer { return app.Answer{Option: optionAllow} }
	next := h.recoverByAMessage()
	if err := next.FollowWoken(ctx(t), h.ref, &recorder{h: h}); err != nil {
		t.Fatal(err)
	}
}

// failingOutput fails to show what a turn writes.
type failingOutput struct{ *recorder }

func (failingOutput) Live(app.Live) error { return errors.New("not shown") }

// A turn that fails as it is followed on a Claude Code an earlier Node
// started does not end it: what it carries goes on.
func TestAFailedTurnDoesNotEndATakenOnProcess(t *testing.T) {
	retireAt(t, time.Hour, time.Hour)
	h := heldHarness(t)
	h.detachDuring("linger", h.logged("lingering"))
	next := h.recoverByAMessage()
	if err := next.FollowWoken(ctx(t), h.ref, failingOutput{&recorder{h: h}}); err == nil {
		t.Fatal("followed though nothing showed")
	}
	if !aliveProc(next, sid) {
		t.Fatal("ended on the turn's failure")
	}
}

// A turn whose follower gave up on it, as when its output could not be
// shown, is still running, however long it stays silent: it is not taken
// for one at rest and ended, and a message meanwhile is refused as for any
// turn still running; once it ends, it goes as any other.
func TestATurnGivenUpOnIsStillRunning(t *testing.T) {
	retireAt(t, 5*time.Millisecond, 20*time.Millisecond)
	h := heldHarness(t)
	h.detachDuring("linger-long", h.logged("lingering"))
	next := h.recoverByAMessageKnowing(known(false))
	if err := next.FollowWoken(ctx(t), h.ref, failingOutput{&recorder{h: h}}); err == nil {
		t.Fatal("followed though nothing showed")
	}
	time.Sleep(300 * time.Millisecond)
	if !aliveProc(next, sid) {
		t.Fatal("ended while its turn ran")
	}
	if _, err := h.turn(ctx(t), "hello"); !errors.Is(err, errTurnRunning) {
		t.Fatalf("the message ended with %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for aliveProc(next, sid) {
		if time.Now().After(deadline) {
			t.Fatal("kept once its turn ended and its work was done")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Once a turn its follower gave up on ends, the process rests as after
// any turn, so that a Node stopping for a while hands it over with its
// work rather than ending it.
func TestATurnGivenUpOnRestsOnceItEnds(t *testing.T) {
	retireAt(t, time.Hour, time.Hour)
	h := heldHarness(t)
	h.detachDuring("linger", h.logged("lingering"))
	next := h.recoverByAMessageKnowing(known(true))
	if err := next.FollowWoken(ctx(t), h.ref, failingOutput{&recorder{h: h}}); err == nil {
		t.Fatal("followed though nothing showed")
	}
	next.mu.Lock()
	p := next.procs[sid].proc
	next.mu.Unlock()
	deadline := time.Now().Add(5 * time.Second)
	for !p.isResting() {
		if time.Now().After(deadline) {
			t.Fatal("never at rest once its turn ended")
		}
		time.Sleep(10 * time.Millisecond)
	}
	next.Detach()
	if !h.held() {
		t.Fatal("ended as the Node stopped, though its work was not known done")
	}
}

// A turn given up on rests once it ends, its result gone where it
// belongs, before the process can be taken: a message in between is
// refused rather than run, so that it is not given that result as its own,
// nor has the holder's logs started again after its turn began, taking its
// start away from a Node that follows it later.
func TestNoTurnStartsBeforeAGivenUpTurnRests(t *testing.T) {
	retireAt(t, time.Hour, time.Hour)
	h := heldHarness(t)
	h.detachDuring("linger", h.logged("lingering"))
	next := h.recoverByAMessageKnowing(known(true))
	reached, gate := make(chan struct{}, 1), make(chan struct{})
	restingGiven = func() {
		reached <- struct{}{}
		<-gate
	}
	defer func() { restingGiven = nil }()
	var once sync.Once
	release := func() { once.Do(func() { close(gate) }) }
	defer release()
	if err := next.FollowWoken(ctx(t), h.ref, failingOutput{&recorder{h: h}}); err == nil {
		t.Fatal("followed though nothing showed")
	}
	select {
	case <-reached:
	case <-time.After(5 * time.Second):
		t.Fatal("the turn never ended")
	}
	// A turn taking it here would be given the ended turn's result as its
	// own, or have its start taken away as the process rests.
	done := h.turnOn(ctx(t), sid, "hello")
	select {
	case err := <-done:
		if !errors.Is(err, errTurnRunning) {
			t.Fatalf("a message before it rested ended with %v", err)
		}
	case <-time.After(300 * time.Millisecond):
		release()
		t.Fatalf("a message before it rested took the process, and ended with %v", <-done)
	}
	release()
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, err := h.turn(ctx(t), "after")
		if err == nil {
			break
		}
		if !errors.Is(err, errTurnRunning) || time.Now().After(deadline) {
			t.Fatalf("once it rested: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if n := h.launches(); n != 1 {
		t.Fatalf("launched %d times", n)
	}
}
