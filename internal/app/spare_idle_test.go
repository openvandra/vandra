package app

import (
	"context"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

// With memory short, one process goes at a time, and one with wakeups only
// once no idle one is left, though it was used longer ago. Nothing is lost
// with an idle one, and nothing is said of it.
func TestMemoryShortEndsIdleProcessesFirst(t *testing.T) {
	f, agent, waking := residentChild(t)
	old, recent := f.startedChild("review", 4), f.startedChild("review", 4)
	for _, id := range []string{sidA, old, recent} {
		f.waitIdle(id)
	}
	agent.waits(f, waking, keptProcess(), 1000)
	agent.waits(f, old, Process{Pid: 8, Idle: true}, 2000)
	agent.waits(f, recent, Process{Pid: 9, Idle: true}, 3000)
	if n := f.trims(false); n != 0 {
		t.Fatalf("stopped %d with memory to spare", n)
	}
	for _, id := range []string{old, recent, waking} {
		agent.runs(t, id)
		if n := f.trims(true); n != 1 {
			t.Fatalf("asked %d to stop, want 1", n)
		}
		if _, live := agent.processes.Load(id); live {
			t.Fatalf("not in turn: %s goes on", id)
		}
		if said := f.session(id).GetLastTurn().GetNote() != nil; said != (id == waking) {
			t.Fatalf("says so: %v", said)
		}
	}
	// What does not say that it is idle stays.
	agent.runs(t, sidA)
	if n := f.trims(true); n != 0 {
		t.Fatalf("stopped %d not known to be idle", n)
	}
}

// One that may have something to lose is no idle one, and holds up no
// other.
func TestMemoryShortSparesIdleProcessesWithSomethingToLose(t *testing.T) {
	f, agent, first := residentChild(t)
	second := f.startedChild("review", 4)
	f.waitIdle(second)
	f.waitIdle(sidA)
	idle := Process{Pid: 8, Idle: true}
	for name, c := range map[string]struct {
		process Process
		checks  error
		change  func(*apppb.Session)
	}{
		"left by an earlier Node": {process: Process{Pid: 8, Idle: true, Carries: true}},
		"wakeups in its project":  {process: idle, checks: ErrWakesDurable},
		"a background task":       {process: idle, change: func(s *apppb.Session) { s.Background = []*apppb.BackgroundTask{{Task: "t", Call: "c"}} }},
	} {
		agent.waits(f, first, c.process, 1000)
		agent.waits(f, second, idle, 2000)
		if c.change != nil {
			f.edit(first, c.change)
		}
		checked := 0
		agent.checkWakes = func(context.Context) error {
			// The first asked about is the one longest unused.
			checked++
			if checked == 1 {
				return c.checks
			}
			return nil
		}
		if n := f.trims(true); n != 1 {
			t.Errorf("%s: asked %d to stop, want 1", name, n)
		}
		agent.runs(t, first)
		if _, live := agent.processes.Load(second); live {
			t.Errorf("%s: the other goes on", name)
		}
		f.edit(first, func(s *apppb.Session) { s.Background = nil })
	}
}

// What came up since it was asked to stop has it stay.
func TestAnIdleProcessIsLookedAtAgainBeforeItEnds(t *testing.T) {
	f, agent, child := residentChild(t)
	agent.waits(f, child, Process{Pid: 8, Idle: true}, 1000)
	checked := 0
	agent.checkWakes = func(context.Context) error {
		checked++
		if checked == 2 {
			agent.processes.Store(child, keptProcess())
		}
		return nil
	}
	if n := f.trims(true); n != 1 || checked != 2 {
		t.Fatalf("asked %d, looked %d times", n, checked)
	}
	agent.runs(t, child)
}
