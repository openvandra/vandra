package claude

import (
	"bytes"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

// A Claude Code at rest with only a Monitor running is not ended to make
// room, whichever of the transcript and Claude Code itself says so; once
// the Monitor ends, it may be, and the log says that it was.
func TestAProcessWithAMonitorIsNotEvicted(t *testing.T) {
	for _, source := range []string{"transcript", "claude code"} {
		t.Run(source, func(t *testing.T) {
			defer func(n int) { maxProcesses = n }(maxProcesses)
			maxProcesses = 1
			retireAt(t, 5*time.Millisecond, 0)
			h := heldHarness(t)
			var log bytes.Buffer
			defer slog.SetDefault(slog.Default())
			slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
			var monitor atomic.Bool
			begin, end := "hello", "hello"
			if source == "transcript" {
				monitor.Store(true)
			} else {
				begin, end = "monitor", "monitor-ends"
			}
			h.agent.PruneAround(func(id string) (bool, bool) { return id == sid && monitor.Load(), true })
			if err := <-h.turnOn(ctx(t), sid, begin); err != nil {
				t.Fatal(err)
			}
			time.Sleep(20 * retireEvery)
			if err := <-h.turnOn(ctx(t), otherSid, "hello"); err != nil {
				t.Fatal(err)
			}
			if h.running(sid) == nil {
				t.Fatal("ended with its Monitor running")
			}
			monitor.Store(false)
			if err := <-h.turnOn(ctx(t), sid, end); err != nil {
				t.Fatal(err)
			}
			if n := h.launches(); n != 2 {
				t.Fatalf("launched %d times", n)
			}
			knownDone(t, h.agent, sid)
			knownDone(t, h.agent, otherSid)
			h.agent.mu.Lock()
			h.agent.procs[sid].used = time.Time{}
			h.agent.mu.Unlock()
			if err := <-h.turnOn(ctx(t), thirdSid, "hello"); err != nil {
				t.Fatal(err)
			}
			if h.running(sid) != nil {
				t.Fatal("kept once its Monitor ended")
			}
			if line := log.String(); !strings.Contains(line, "level=INFO") || !strings.Contains(line, "session="+sid) || !strings.Contains(line, "processes=2") {
				t.Fatalf("logged %q", line)
			}
		})
	}
}

func TestArchiveStopProtectsMonitor(t *testing.T) {
	harness := newHarness(t)
	if _, err := harness.turn(ctx(t), "monitor"); err != nil {
		t.Fatal(err)
	}
	if err := harness.agent.StopForArchive(ctx(t), harness.ref); err == nil || harness.running(sid) == nil {
		t.Fatal("stopped with an active Monitor")
	}
	if _, err := harness.turn(ctx(t), "monitor-ends"); err != nil {
		t.Fatal(err)
	}
	if err := harness.agent.StopForArchive(ctx(t), harness.ref); err != nil || !harness.agent.Dormant(ctx(t), harness.ref) {
		t.Fatalf("archive after Monitor ended: %v", err)
	}
}

// What Claude Code runs for itself holds no process.
func TestHousekeepingIsNoWork(t *testing.T) {
	h := newHarness(t)
	for prompt, want := range map[string]bool{"housekeeping": false, "monitor": true} {
		if _, err := h.turn(ctx(t), prompt); err != nil {
			t.Fatal(err)
		}
		if got := h.running(sid).hasTasks(); got != want {
			t.Fatalf("%s: tasks %v", prompt, got)
		}
		if got, err := h.agent.Processes(ctx(t)); err != nil || got[sid].Tasks != want {
			t.Fatalf("%s: %+v, %v", prompt, got, err)
		}
	}
}

// A Monitor only Claude Code told of is known to the next Node too, which
// has it from the holder, until Claude Code says that it ended.
func TestTheNextNodeKnowsOfAMonitor(t *testing.T) {
	retireAt(t, 5*time.Millisecond, 0)
	h := heldHarness(t)
	h.agent.PruneAround(known(false))
	if _, err := h.turn(ctx(t), "monitor"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * retireEvery)
	h.agent.Detach()
	next := h.nextNode()
	next.PruneAround(known(false))
	next.Woken(func(string) {})
	time.Sleep(20 * retireEvery)
	if processes(next) != 1 {
		t.Fatal("ended with its Monitor running")
	}
	if err := next.Turn(ctx(t), h.ref, app.Prompt{Text: "monitor-ends"}, &recorder{h: h}); err != nil {
		t.Fatal(err)
	}
	if n := h.launches(); n != 1 {
		t.Fatalf("launched %d times", n)
	}
	deadline := time.Now().Add(5 * time.Second)
	for processes(next) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("kept once its Monitor ended")
		}
		time.Sleep(retireEvery)
	}
}

// running is the process of session id, nil if it has none.
func (h *harness) running(id string) *process {
	h.agent.mu.Lock()
	defer h.agent.mu.Unlock()
	if cur := h.agent.procs[id]; cur != nil {
		return cur.proc
	}
	return nil
}
