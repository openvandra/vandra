package claude

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

// wokeOf records the sessions the agent says begin a turn on their own.
func wokeOf(h *harness) <-chan string {
	woke := make(chan string, 8)
	h.agent.Woken(func(id string) { woke <- id })
	return woke
}

func awaitWoke(t *testing.T, woke <-chan string) {
	t.Helper()
	select {
	case id := <-woke:
		if id != sid {
			t.Fatalf("woke %q", id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("not told of the turn Claude Code began")
	}
}

func replied(got []string, prompt string) bool {
	return slices.ContainsFunc(got, func(g string) bool {
		return strings.HasPrefix(g, "final-"+prompt+"<") && strings.HasSuffix(g, "=agent:You said: "+prompt)
	})
}

// A turn Claude Code begins on its own after one of the Node's, whether
// at once or a while later, is told of and followed through to its end.
func TestTurnBegunOnItsOwnIsFollowed(t *testing.T) {
	for _, prompt := range []string{"wake", "wake-now"} {
		t.Run(prompt, func(t *testing.T) {
			h := newHarness(t)
			woke := wokeOf(h)
			if _, err := h.turn(ctx(t), prompt); err != nil {
				t.Fatal(err)
			}
			awaitWoke(t, woke)
			if !h.agent.Awake(h.ref) {
				t.Fatal("not awake")
			}
			r := &recorder{h: h}
			if err := h.agent.FollowWoken(ctx(t), h.ref, r); err != nil {
				t.Fatal(err)
			}
			if !replied(r.got, "news") {
				t.Fatalf("followed %q", r.got)
			}
			if h.agent.Awake(h.ref) {
				t.Fatal("still awake once followed")
			}
			if err := h.agent.FollowWoken(ctx(t), h.ref, &recorder{h: h}); err != app.ErrNoTurn {
				t.Fatalf("following again: %v", err)
			}
		})
	}
}

func TestDormantCleansAProcessThatExitedAtRest(t *testing.T) {
	h := heldHarness(t)
	if _, err := h.turn(ctx(t), "one"); err != nil {
		t.Fatal(err)
	}
	p := h.running(sid)
	p.h.Kill()
	select {
	case <-p.done:
	case <-ctx(t).Done():
		t.Fatal("process did not exit")
	}
	if !h.agent.Dormant(ctx(t), h.ref) {
		t.Fatal("exited resting process still blocks dormancy")
	}
	if h.running(sid) != nil {
		t.Fatal("dead process was not removed")
	}
}

type failedArchiveBind struct{ *recorder }

func (failedArchiveBind) Bind(string) error { return context.Canceled }

func TestArchiveAfterFirstBindFails(t *testing.T) {
	h := heldHarness(t)
	output := failedArchiveBind{&recorder{h: h}}
	if err := h.agent.Turn(ctx(t), h.ref, app.Prompt{Text: "one"}, output); err != context.Canceled {
		t.Fatalf("bind: %v", err)
	}
	if err := h.agent.StopForArchive(ctx(t), h.ref); err != nil || !h.agent.Dormant(ctx(t), h.ref) {
		t.Fatalf("archive after failed bind: %v", err)
	}
}

// A turn of the Node's given while one Claude Code began on its own goes
// unfollowed takes that one in and ends with its own reply, not the
// other's.
func TestTurnAfterOneBegunOnItsOwnEndsWithItsOwn(t *testing.T) {
	h := newHarness(t)
	woke := wokeOf(h)
	if _, err := h.turn(ctx(t), "wake"); err != nil {
		t.Fatal(err)
	}
	awaitWoke(t, woke)
	got, err := h.turn(ctx(t), "hello")
	if err != nil {
		t.Fatal(err)
	}
	if !replied(got, "news") || !replied(got, "hello") {
		t.Fatalf("emitted %q", got)
	}
	if h.agent.Awake(h.ref) {
		t.Fatal("still awake")
	}
}

// With no process, or none awake, there is nothing to follow.
func TestNothingToFollowWhileAsleep(t *testing.T) {
	h := newHarness(t)
	if h.agent.Awake(h.ref) || h.agent.FollowWoken(ctx(t), h.ref, &recorder{h: h}) != app.ErrNoTurn {
		t.Fatal("followed a session with no process")
	}
	if _, err := h.turn(ctx(t), "one"); err != nil {
		t.Fatal(err)
	}
	if h.agent.Awake(h.ref) || h.agent.FollowWoken(ctx(t), h.ref, &recorder{h: h}) != app.ErrNoTurn {
		t.Fatal("followed a process at rest")
	}
	if _, err := h.turn(ctx(t), "two"); err != nil {
		t.Fatal(err)
	}
}

// Room is made by ending the process longest without a turn among those
// known done with any work of their own; never one at work, running a
// turn or one it began on its own, nor one whose background tasks run or
// are not known.
func TestRoomIsMadeFromTheLongestAtRest(t *testing.T) {
	retireAt(t, time.Hour, time.Minute)
	now := time.Now()
	proc := func(awake bool) *process {
		p := &process{done: make(chan struct{}), caughtUp: make(chan struct{}), awake: awake}
		close(p.caughtUp)
		p.heard.Store(now.Add(-time.Hour).UnixNano())
		return p
	}
	done := now.Add(-time.Hour)
	a := &Agent{procs: map[string]*session{
		"busy":    {proc: proc(false), busy: true, used: now.Add(-5 * time.Hour), doneSince: done},
		"awake":   {proc: proc(true), used: now.Add(-4 * time.Hour), doneSince: done},
		"unknown": {proc: proc(false), used: now.Add(-3 * time.Hour)},
		"old":     {proc: proc(false), used: now.Add(-2 * time.Hour), doneSince: done},
		"new":     {proc: proc(false), used: now.Add(-time.Hour), doneSince: done},
	}}
	if got := a.idlest(); got != "old" {
		t.Fatalf("made room from %q", got)
	}
	delete(a.procs, "old")
	if got := a.idlest(); got != "new" {
		t.Fatalf("made room from %q", got)
	}
	delete(a.procs, "new")
	if got := a.idlest(); got != "" {
		t.Fatalf("made room from %q, which may be at work", got)
	}
}

// A turn Claude Code began on its own that went unfollowed long enough
// to outgrow what is held of it still ends when followed: its end is
// never let go of.
func TestLongTurnBegunOnItsOwnEndsWhenFollowedLate(t *testing.T) {
	h := newHarness(t)
	woke := wokeOf(h)
	if _, err := h.turn(ctx(t), "wake-long"); err != nil {
		t.Fatal(err)
	}
	awaitWoke(t, woke)
	if err := waitMCPLog(ctx(t), h.logged("long news ended")); err != nil {
		t.Fatal(err)
	}
	c, cancel := context.WithTimeout(ctx(t), 2*time.Second)
	defer cancel()
	if err := h.agent.FollowWoken(c, h.ref, &recorder{h: h}); err != nil {
		t.Fatalf("following: %v", err)
	}
	if _, err := h.turn(ctx(t), "after"); err != nil {
		t.Fatal(err)
	}
}

// A Node tool called in a turn Claude Code began on its own, before the
// Node follows that turn, is answered by the turn once followed.
func TestToolCalledBeforeAWokenTurnIsFollowedIsAnswered(t *testing.T) {
	h := newHarness(t)
	h.ref.Tools = nodeTools()
	woke := wokeOf(h)
	if _, err := h.turn(ctx(t), "wake-mcp"); err != nil {
		t.Fatal(err)
	}
	awaitWoke(t, woke)
	if err := waitMCPLog(ctx(t), h.logged("mcp news called")); err != nil {
		t.Fatal(err)
	}
	// Long enough for a call nobody serves to have been refused.
	time.Sleep(100 * time.Millisecond)
	r := &recorder{h: h, call: func(context.Context, string, json.RawMessage) (string, error) { return "tool text", nil }}
	if err := h.agent.FollowWoken(ctx(t), h.ref, r); err != nil {
		t.Fatal(err)
	}
	if len(r.calls) != 1 {
		t.Fatalf("calls: %+v", r.calls)
	}
	h.mcpCallResult("tool text", false)
}

// A Node tool called in a turn Claude Code began on its own that the Node
// never follows is refused after a while, not left waiting.
func TestToolCalledInAWokenTurnNobodyFollowsIsRefused(t *testing.T) {
	defer func(d time.Duration) { mcpWait = d }(mcpWait)
	mcpWait = 50 * time.Millisecond
	h := newHarness(t)
	h.ref.Tools = nodeTools()
	woke := wokeOf(h)
	if _, err := h.turn(ctx(t), "wake-mcp"); err != nil {
		t.Fatal(err)
	}
	awaitWoke(t, woke)
	if err := waitMCPLog(ctx(t), func() bool { return len(h.mcpReplies("mcp-call-")) > 0 }); err != nil {
		t.Fatal(err)
	}
	h.mcpCallResult("no turn is running", true)
}

func TestTaskNotificationAloneStaysIdle(t *testing.T) {
	h := newHarness(t)
	woke := wokeOf(h)
	if _, err := h.turn(ctx(t), "notify-only"); err != nil {
		t.Fatal(err)
	}
	if err := waitMCPLog(ctx(t), h.logged("notified")); err != nil {
		t.Fatal(err)
	}
	// A reply on the same stream puts the notification behind us.
	p := h.agent.procs[h.ref.ID].proc
	if _, err := p.control(ctx(t), map[string]any{"subtype": "get_settings"}); err != nil {
		t.Fatal(err)
	}
	if h.agent.Awake(h.ref) || len(woke) > 0 {
		t.Fatal("notification woke the session")
	}
}

func TestInputDuringPendingWake(t *testing.T) {
	for _, prompt := range []string{"merged", "no-replay", "separate"} {
		t.Run(prompt, func(t *testing.T) {
			h := newHarness(t)
			woke := wokeOf(h)
			if _, err := h.turn(ctx(t), "wake-pending"); err != nil {
				t.Fatal(err)
			}
			awaitWoke(t, woke)
			c, cancel := context.WithCancelCause(ctx(t))
			defer cancel(nil)
			timer := time.AfterFunc(3*time.Second, func() { cancel(app.ErrDetached) })
			defer timer.Stop()
			got, err := h.turn(c, prompt)
			if err != nil {
				t.Fatalf("following %s: %v, output %v", prompt, err, got)
			}
			if !replied(got, "news") || prompt == "separate" && !replied(got, prompt) {
				t.Fatalf("emitted %q", got)
			}
			if h.agent.Awake(h.ref) {
				t.Fatal("still awake")
			}
		})
	}
}

func TestResumedInputWaitsForItsReplyAfterBackgroundCleanup(t *testing.T) {
	h := newHarness(t)
	got, err := h.turn(ctx(t), "after-background")
	if err != nil || !replied(got, "after-background") {
		t.Fatalf("resumed turn ended at background cleanup: %v, %q", err, got)
	}
}

func TestQueuedInputDoesNotHideFailureOrItsOwnEmptyResult(t *testing.T) {
	for _, tc := range []struct{ started, failed bool }{{false, true}, {true, false}} {
		tr := &turn{ctx: t.Context(), inputID: "mine"}
		_, _ = tr.handle(frame{Type: "command_lifecycle", CommandUUID: "mine", State: "queued"})
		if tc.started {
			_, _ = tr.handle(frame{Type: "command_lifecycle", CommandUUID: "mine", State: "started"})
		}
		done, err := tr.handle(frame{Type: "result", Subtype: "success", IsError: tc.failed, Turns: new(int)})
		if !done || (err != nil) != tc.failed {
			t.Fatalf("input %+v: done=%v err=%v", tc, done, err)
		}
	}
}
