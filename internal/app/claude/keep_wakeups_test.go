package claude

import (
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
	"github.com/openvandra/vandra/internal/apppb"
)

// The list has what ScheduleWakeup set and what CronCreate set once alike:
// the tools called since the last one tell them apart, where they can.
func TestHowAWakeupWasScheduled(t *testing.T) {
	p := &process{}
	for _, step := range []struct {
		tools schedulers
		list  string
		want  []apppb.WakeupKind
	}{
		{schedulers{}, `[{"id":"a"}]`, []apppb.WakeupKind{0}},
		{schedulers{Self: true}, `[{"id":"a"},{"id":"b"}]`, []apppb.WakeupKind{0, apppb.WakeupKind_WAKEUP_KIND_SELF}},
		{schedulers{Cron: true}, `[{"id":"b"},{"id":"c"},{"id":"d","recurring":true}]`, []apppb.WakeupKind{apppb.WakeupKind_WAKEUP_KIND_SELF, apppb.WakeupKind_WAKEUP_KIND_ONCE, apppb.WakeupKind_WAKEUP_KIND_RECURRING}},
		{schedulers{Cron: true, Self: true}, `[{"id":"c"},{"id":"e"}]`, []apppb.WakeupKind{apppb.WakeupKind_WAKEUP_KIND_ONCE, 0}},
	} {
		if step.tools.any() {
			p.scheduling(step.tools)
		}
		p.setWakeups([]byte(`{"session_crons":` + step.list + `}`))
		p.wakeups = p.wakeups.keep().wakeups()
		var got []apppb.WakeupKind
		for _, w := range p.wakeups.list {
			got = append(got, w.Kind)
		}
		if !slices.Equal(got, step.want) {
			t.Fatalf("%s after %+v: %v, want %v", step.list, step.tools, got, step.want)
		}
	}
}

// What a turn cut short scheduled is in no list: the last one is told of
// as such, until a turn completes.
func TestAListIsStaleOnceMoreIsScheduled(t *testing.T) {
	h := newHarness(t)
	stale := func(want bool) {
		t.Helper()
		got, err := h.agent.Processes(ctx(t))
		if p := got[sid]; err != nil || p.WakeupsStale != want || len(p.Wakeups) != 1 {
			t.Fatalf("listed as %+v, %v, want stale %v", p, err, want)
		}
	}
	if _, err := h.turn(ctx(t), "cron"); err != nil {
		t.Fatal(err)
	}
	stale(false)
	h.running(sid).scheduling(schedulers{Self: true})
	stale(true)
	if _, err := h.turn(ctx(t), "cron"); err != nil {
		t.Fatal(err)
	}
	stale(false)
}

// A process is said to be idle only once it is known to have nothing to
// lose: the Node ends such a one for its memory.
func TestAProcessIsIdleOnceItHasNothingToLose(t *testing.T) {
	retireAt(t, 5*time.Millisecond, 0)
	for name, c := range map[string]struct {
		prompt string
		change func(*process)
		want   bool
	}{
		"nothing scheduled":   {prompt: "cron-cancelled", want: true},
		"a wakeup scheduled":  {prompt: "cron"},
		"one saved elsewhere": {prompt: "cron-durable"},
		"one not listed yet":  {prompt: "cron-cancelled", change: func(p *process) { p.scheduling(schedulers{Self: true}) }},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			var tasks atomic.Bool
			h.agent.PruneAround(func(string) (bool, bool) { return tasks.Load(), true })
			if _, err := h.turn(ctx(t), c.prompt); err != nil {
				t.Fatal(err)
			}
			knownDone(t, h.agent, sid)
			if c.change != nil {
				c.change(h.running(sid))
			}
			idle := func() bool {
				got, err := h.agent.Processes(ctx(t))
				if err != nil || got[sid].Pid == 0 {
					t.Fatalf("listed as %+v, %v", got[sid], err)
				}
				return got[sid].Idle
			}
			if got := idle(); got != c.want {
				t.Fatalf("idle: %v, want %v", got, c.want)
			}
			tasks.Store(true)
			for end := time.Now().Add(5 * time.Second); idle(); time.Sleep(time.Millisecond) {
				if time.Now().After(end) {
					t.Fatal("idle with background tasks")
				}
			}
		})
	}
}

// unheld has no holder left for session id.
func (h *harness) unheld(id string) {
	h.t.Helper()
	socket, err := h.agent.socket(id)
	if err != nil {
		h.t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		held, err := agentprocess.Attach(ctx(h.t), socket)
		if errors.Is(err, agentprocess.ErrNotHeld) {
			return
		}
		if err == nil {
			held.Release()
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("still held: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A Node that is told to end, rather than to hand over, leaves none.
func TestAClosedNodeEndsWhatHasAWakeupScheduled(t *testing.T) {
	h := heldHarness(t)
	h.agent.PruneAround(known(false))
	if _, err := h.turn(ctx(t), "cron"); err != nil {
		t.Fatal(err)
	}
	if h.wakes() == "" {
		t.Fatal("nothing scheduled")
	}
	pid := h.running(sid).h.Pid
	h.agent.Close()
	h.gone(pid)
	h.unheld(sid)
}

// What ends a Claude Code at rest ends the wakeups scheduled in it: each
// of these has a session schedule one, does what may end its process, and
// has the process still there.
func TestAScheduledWakeupOutlastsWhatEndsAProcessAtRest(t *testing.T) {
	for name, act := range map[string]func(t *testing.T, h *harness) *Agent{
		"room made for another session": func(t *testing.T, h *harness) *Agent {
			if err := <-h.turnOn(ctx(t), otherSid, "hello"); err != nil {
				t.Fatal(err)
			}
			return h.agent
		},
		"node restarted at rest": func(t *testing.T, h *harness) *Agent {
			h.agent.Detach()
			next := h.nextNode()
			next.PruneAround(known(true))
			next.Woken(func(string) {})
			return next
		},
		"node restarted then settled": func(t *testing.T, h *harness) *Agent {
			// Handed over for now, as one just used is.
			h.agent.mu.Lock()
			h.agent.procs[sid].doneSince = time.Time{}
			h.agent.tasked = known(true)
			h.agent.mu.Unlock()
			h.agent.Detach()
			next := h.nextNode()
			next.PruneAround(known(false))
			next.Woken(func(string) {})
			if processes(next) != 1 {
				t.Fatal("never taken on")
			}
			time.Sleep(40 * retireEvery)
			return next
		},
		"program updated": func(t *testing.T, h *harness) *Agent {
			h.agent.mu.Lock()
			h.agent.procs[sid].proc.installed = "an earlier program"
			h.agent.mu.Unlock()
			if _, err := h.turn(ctx(t), "hello"); err != nil {
				t.Fatal(err)
			}
			return h.agent
		},
	} {
		t.Run(name, func(t *testing.T) {
			defer func(n int) { maxProcesses = n }(maxProcesses)
			maxProcesses = 1
			retireAt(t, 5*time.Millisecond, 0)
			h := heldHarness(t)
			h.agent.PruneAround(known(false))
			if _, err := h.turn(ctx(t), "cron"); err != nil {
				t.Fatal(err)
			}
			if h.wakes() == "" {
				t.Fatal("nothing scheduled")
			}
			h.ref.Native = native(h.ref)
			knownDone(t, h.agent, sid)
			pid := h.running(sid).h.Pid
			agent := act(t, h)
			agent.mu.Lock()
			cur := agent.procs[sid]
			kept := cur != nil && cur.ending == nil && cur.proc != nil && cur.proc.alive() && cur.proc.h.Pid == pid
			agent.mu.Unlock()
			if !kept {
				t.Fatal("the process was ended, and its wakeup lost")
			}
			got, err := agent.Processes(ctx(t))
			if err != nil || got[sid].Wakes == "" || len(got[sid].Wakeups) != 1 {
				t.Fatalf("listed as %+v, %v", got[sid], err)
			}
			if w := got[sid].Wakeups[0]; w.GetKind() != apppb.WakeupKind_WAKEUP_KIND_RECURRING || w.GetSchedule() == "" || w.GetDueMs() == 0 {
				t.Fatalf("its wakeup is listed as %v", w)
			}
			// It can still be stopped, and archived then.
			if err := agent.StopSession(ctx(t), h.ref); err != nil {
				t.Fatal(err)
			}
			h.gone(pid)
			h.unheld(sid)
			if !agent.Dormant(ctx(t), h.ref) {
				t.Fatal("not to be archived once stopped")
			}
		})
	}
}
