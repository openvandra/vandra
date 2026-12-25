package claude

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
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

// Releases that list what a resumed session took up again are believed.
func TestArchiveStopHeedsWakeupsListedOnResume(t *testing.T) {
	h := newHarness(t)
	if _, err := h.turn(ctx(t), "cron"); err != nil {
		t.Fatal(err)
	}
	h.ref.Native = native(h.ref)
	resume := func(crons string) {
		t.Setenv("VANDRA_FAKE_CRONS", crons)
		if err := h.agent.StopSession(ctx(t), h.ref); err != nil {
			t.Fatal(err)
		}
		if err := h.agent.StartSession(ctx(t), h.ref); err != nil {
			t.Fatal(err)
		}
	}
	resume(`[{"id":"job","schedule":"17 3 * * *","recurring":true}]`)
	if got := h.wakes(); got != "cron 17 3 * * *" {
		t.Fatalf("wakes %q", got)
	}
	h.keepsRunning(nil)
	// What is no list leaves it to the transcript, which has a schedule.
	for _, crons := range []string{`null`, `{"jobs":[]}`, `["job"]`} {
		resume(crons)
		h.keepsRunning(app.ErrWakesUnknown)
	}
	resume(`[]`)
	h.archives()
}

// The transcript has none of what a subagent scheduled: the list has, and
// one that cannot be read does not make it nothing.
func TestArchiveStopHeedsWhatASubagentScheduled(t *testing.T) {
	h := newHarness(t)
	if _, err := h.turn(ctx(t), "cron-by-subagent"); err != nil {
		t.Fatal(err)
	}
	if got := h.wakes(); !strings.HasPrefix(got, "next at ") {
		t.Fatalf("wakes %q", got)
	}
	h.keepsRunning(nil)
	if _, err := h.turn(ctx(t), "cron-cancelled"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.turn(ctx(t), "cron-by-subagent-unreadable"); err != nil {
		t.Fatal(err)
	}
	h.keepsRunning(app.ErrWakesUnknown)
}

// What was called is remembered over lists that cannot be read, and only
// until one can: once the wakeup is deleted, or has fired, none holds the
// session. With no such list ever, a person can still stop the process,
// and archive then.
func TestAnUnreadableListHoldsASessionOnlyForAWhile(t *testing.T) {
	for _, after := range []string{"cron-cancelled", "wakeup-fired", "stopped"} {
		t.Run(after, func(t *testing.T) {
			h := newHarness(t)
			for range 2 {
				if _, err := h.turn(ctx(t), "cron-by-subagent-unreadable"); err != nil {
					t.Fatal(err)
				}
				h.keepsRunning(app.ErrWakesUnknown)
			}
			if after == "stopped" {
				h.running(sid).setWakeups([]byte(`{}`))
				h.keepsRunning(app.ErrWakesUnknown)
				// With no process left, archiving asks no more of it.
				if err := h.agent.StopSession(ctx(t), h.ref); err != nil || !h.agent.Dormant(ctx(t), h.ref) {
					t.Fatalf("not dormant once stopped: %v", err)
				}
				return
			}
			if _, err := h.turn(ctx(t), after); err != nil {
				t.Fatal(err)
			}
			if w := h.running(sid).wakeups; w.called || !w.known {
				t.Fatalf("still remembers %+v", w)
			}
			h.archives()
		})
	}
}

// A wakeup whose time cannot be read is one at a time not known, and
// leaves the others as they are.
func TestAWakeupAtAnUnreadableTimeIsStillListed(t *testing.T) {
	const due = 4102444800000
	for _, c := range []struct {
		list  string
		count int
		next  int64
	}{
		{`[{"schedule":"* * * * *","next_fire_at":4102444800000.0283}]`, 1, due},
		{`[{"schedule":"* * * * *","next_fire_at":"soon"},{"schedule":"1 * * * *","next_fire_at":4102444800000}]`, 2, due},
		{`[{"next_fire_at":{"at":1}},{"next_fire_at":null},{"next_fire_at":-1},{"next_fire_at":1e300},{"next_fire_at":1e999}]`, 5, 0},
		{`[{"schedule":7,"next_fire_at":4102444800000}]`, 1, due},
	} {
		p := &process{}
		p.setWakeups([]byte(`{"session_crons":` + c.list + `}`))
		// Those at no known time come first.
		if w := p.wakeups; !w.known || w.count != c.count || w.list[c.count-1].Next != c.next {
			t.Errorf("%s: %+v", c.list, w)
		}
	}
}

// The answer to initialize is taken after what followed it may have been.
func TestInitialWakeupsDoNotReplaceLaterOnes(t *testing.T) {
	p := &process{init: []byte(`{"work_in_flight":{"session_cron_list":[]}}`)}
	p.scheduling(schedulers{Cron: true})
	p.initWakeups()
	if p.wakeups.known || !p.wakeups.called {
		t.Fatalf("an older list hid a schedule: %+v", p.wakeups)
	}
}

// A schedule saved in the project is in no list, which being empty says
// nothing of it, in the process that made it and in one resuming it.
func TestArchiveStopHeedsDurableSchedules(t *testing.T) {
	t.Setenv("VANDRA_FAKE_CRONS", `[]`)
	h := newHarness(t)
	if _, err := h.turn(ctx(t), "cron-durable"); err != nil {
		t.Fatal(err)
	}
	h.keepsRunning(app.ErrWakesDurable)
	if _, err := h.turn(ctx(t), "cron-cancelled"); err != nil {
		t.Fatal(err)
	}
	h.keepsRunning(app.ErrWakesDurable)
	h.restarts()
	h.keepsRunning(app.ErrWakesDurable)
	if err := h.agent.CheckWakes(ctx(t), h.ref); !errors.Is(err, app.ErrWakesDurable) {
		t.Fatalf("checked with %v", err)
	}
	// The way out: with no process, nothing holds the session.
	if err := h.agent.StopSession(ctx(t), h.ref); err != nil || !h.agent.Dormant(ctx(t), h.ref) {
		t.Fatalf("not dormant once stopped: %v", err)
	}
}

func TestArchiveStopOfASessionWithNothingDurable(t *testing.T) {
	t.Setenv("VANDRA_FAKE_CRONS", `[]`)
	h := newHarness(t)
	for _, prompt := range []string{"cron-not-durable", `explain CronCreate {"durable":true}`} {
		if _, err := h.turn(ctx(t), prompt); err != nil {
			t.Fatal(err)
		}
	}
	h.restarts()
	h.archives()

	fresh := newHarness(t)
	if _, err := fresh.turn(ctx(t), "cron-not-durable"); err != nil {
		t.Fatal(err)
	}
	// A session begun by the process is not read for what it scheduled.
	if err := os.Remove(fresh.agent.TranscriptPath(fresh.ref)); err != nil {
		t.Fatal(err)
	}
	fresh.archives()
}

// Whether archiving would then be refused is told with the turn running,
// for it not to be stopped in vain.
func TestCheckWakesDuringATurn(t *testing.T) {
	for name, tc := range map[string]struct {
		before []string
		turn   string
		want   error
	}{
		"resumed after scheduling":   {[]string{"cron", "cron-cancelled"}, "nothing-interrupted", app.ErrWakesUnknown},
		"scheduled in this turn":     {nil, "cron-interrupted", app.ErrWakesUnknown},
		"resumed, never scheduled":   {[]string{"explain CronCreate"}, "nothing-interrupted", nil},
		"never resumed or scheduled": {nil, "nothing-interrupted", nil},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			for _, prompt := range tc.before {
				if _, err := h.turn(ctx(t), prompt); err != nil {
					t.Fatal(err)
				}
			}
			if err := h.agent.StopSession(ctx(t), h.ref); err != nil {
				t.Fatal(err)
			}
			c, cancel := context.WithCancel(ctx(t))
			defer cancel()
			done := h.turnOn(c, sid, tc.turn)
			for !h.logged("scheduled")() {
				time.Sleep(time.Millisecond)
			}
			if tc.turn == "cron-interrupted" {
				// The transcript may be behind what the process said.
				if err := os.WriteFile(h.agent.TranscriptPath(h.ref), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			// The agent reads what the fake wrote a moment after.
			var err error
			for range 200 {
				if err = h.agent.CheckWakes(ctx(t), h.ref); errors.Is(err, tc.want) {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			waiting(t, done)
			cancel()
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		})
	}
}

// restarts has the session's process replaced by one resuming it.
func (h *harness) restarts() {
	h.t.Helper()
	h.ref.Native = native(h.ref)
	if err := h.agent.StopSession(ctx(h.t), h.ref); err != nil {
		h.t.Fatal(err)
	}
	if err := h.agent.StartSession(ctx(h.t), h.ref); err != nil {
		h.t.Fatal(err)
	}
}

// A resumed session that only spoke of the tools never used them.
func TestArchiveStopOfAResumedSessionThatScheduledNothing(t *testing.T) {
	h := newHarness(t)
	if _, err := h.turn(ctx(t), "explain CronCreate"); err != nil {
		t.Fatal(err)
	}
	h.restarts()
	h.archives()
}

// A list in no known shape is no list, and an empty one still is.
func TestArchiveStopWithoutAReadableList(t *testing.T) {
	h := newHarness(t)
	for _, prompt := range []string{"cron", "cron-cancelled"} {
		if _, err := h.turn(ctx(t), prompt); err != nil {
			t.Fatal(err)
		}
	}
	for _, input := range []string{`{}`, `{"session_crons":null}`, `{"session_crons":{"jobs":[]}}`, `{"session_crons":["job"]}`} {
		h.running(sid).setWakeups([]byte(input))
		h.keepsRunning(app.ErrWakesUnknown)
	}
	h.running(sid).setWakeups([]byte(`{"session_crons":[]}`))
	h.archives()
}

func TestArchiveStopWithoutAReadableTranscript(t *testing.T) {
	h := newHarness(t)
	if _, err := h.turn(ctx(t), "explain CronCreate"); err != nil {
		t.Fatal(err)
	}
	h.restarts()
	path := h.agent.TranscriptPath(h.ref)
	kept, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	h.keepsRunning(app.ErrWakesUnknown)
	// One that opens and cannot be read.
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	h.keepsRunning(app.ErrWakesUnknown)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, kept, 0o600); err != nil {
		t.Fatal(err)
	}
	h.archives()
}

// whileReading runs do once, as reading the transcript asks whether to go
// on.
type whileReading struct {
	context.Context
	do func()
}

func (c whileReading) Err() error {
	c.do()
	return c.Context.Err()
}

func TestArchiveStopSparesAProcessItDidNotCheck(t *testing.T) {
	h := newHarness(t)
	if _, err := h.turn(ctx(t), "explain CronCreate"); err != nil {
		t.Fatal(err)
	}
	h.restarts()
	checked := h.running(sid)
	err := h.agent.StopForArchive(whileReading{ctx(t), sync.OnceFunc(h.restarts)}, h.ref)
	now := h.running(sid)
	if err == nil || now == nil || now == checked || !now.alive() {
		t.Fatalf("stopped the process started since: %v", err)
	}
}
