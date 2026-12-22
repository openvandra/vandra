package claude

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app"
)

// wakes is when the agent says session sid is to be woken.
func (h *harness) wakes() string {
	h.t.Helper()
	got, err := h.agent.Processes(ctx(h.t))
	if err != nil {
		h.t.Fatal(err)
	}
	return got[sid].Wakes
}

func (h *harness) archives() {
	h.t.Helper()
	if err := h.agent.StopForArchive(ctx(h.t), h.ref); err != nil || !h.agent.Dormant(ctx(h.t), h.ref) {
		h.t.Fatalf("not stopped for archiving: %v", err)
	}
}

func (h *harness) keepsRunning(want error) {
	h.t.Helper()
	err := h.agent.StopForArchive(ctx(h.t), h.ref)
	if err == nil || h.running(sid) == nil || !h.running(sid).alive() {
		h.t.Fatal("stopped with a wakeup scheduled")
	}
	if want != nil && !errors.Is(err, want) {
		h.t.Fatalf("refused with %v, want %v", err, want)
	}
}

func TestArchiveStopProtectsScheduledWakeups(t *testing.T) {
	h := newHarness(t)
	if _, err := h.turn(ctx(t), "cron"); err != nil {
		t.Fatal(err)
	}
	if got := h.wakes(); !strings.HasPrefix(got, "next at "+time.Now().Add(time.Hour).Format("2006-01-02")) {
		t.Fatalf("wakes %q", got)
	}
	h.keepsRunning(nil)
	if _, err := h.turn(ctx(t), "cron-cancelled"); err != nil {
		t.Fatal(err)
	}
	if got := h.wakes(); got != "" {
		t.Fatalf("wakes %q once cancelled", got)
	}
	h.archives()
}

func TestArchiveStopAfterAWakeupFired(t *testing.T) {
	h := newHarness(t)
	woke := wokeOf(h)
	if _, err := h.turn(ctx(t), "wakeup"); err != nil {
		t.Fatal(err)
	}
	if got := h.wakes(); got != "cron 38 3 * * *" {
		t.Fatalf("wakes %q", got)
	}
	h.keepsRunning(nil)
	if _, err := h.running(sid).control(ctx(t), map[string]any{"subtype": "fire"}); err != nil {
		t.Fatal(err)
	}
	awaitWoke(t, woke)
	if err := h.agent.FollowWoken(ctx(t), h.ref, &recorder{h: h}); err != nil {
		t.Fatal(err)
	}
	h.archives()
}

// A person may stop the process, wakeups and all. Resumed, whether it took
// any up again is not known until it completes a turn.
func TestArchiveStopAfterAScheduleIsResumed(t *testing.T) {
	h := newHarness(t)
	if _, err := h.turn(ctx(t), "cron"); err != nil {
		t.Fatal(err)
	}
	if err := h.agent.StopSession(ctx(t), h.ref); err != nil || !h.agent.Dormant(ctx(t), h.ref) {
		t.Fatalf("not dormant once stopped: %v", err)
	}
	h.ref.Native = native(h.ref)
	if err := h.agent.StartSession(ctx(t), h.ref); err != nil {
		t.Fatal(err)
	}
	h.keepsRunning(app.ErrWakesUnknown)
	if _, err := h.turn(ctx(t), "cron-cancelled"); err != nil {
		t.Fatal(err)
	}
	h.archives()
}

// An interrupted turn has no Stop hook to list what it scheduled.
func TestArchiveStopAfterAnInterruptedSchedule(t *testing.T) {
	h := newHarness(t)
	c, cancel := context.WithCancel(ctx(t))
	done := h.turnOn(c, sid, "cron-interrupted")
	for !h.logged("scheduled")() {
		time.Sleep(time.Millisecond)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	h.keepsRunning(app.ErrWakesUnknown)
}

// A resumed session that only spoke of the tools never used them.
func TestArchiveStopOfAResumedSessionThatScheduledNothing(t *testing.T) {
	h := newHarness(t)
	if _, err := h.turn(ctx(t), "explain CronCreate"); err != nil {
		t.Fatal(err)
	}
	h.ref.Native = native(h.ref)
	if err := h.agent.StopSession(ctx(t), h.ref); err != nil {
		t.Fatal(err)
	}
	if err := h.agent.StartSession(ctx(t), h.ref); err != nil {
		t.Fatal(err)
	}
	h.archives()
}
