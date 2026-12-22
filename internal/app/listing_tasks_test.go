package app

import (
	"context"
	"sync/atomic"
	"testing"
)

type listing struct {
	*gate
	tasks atomic.Bool
}

func (l *listing) Processes(context.Context) (map[string]Process, error) {
	return map[string]Process{sid: {Tasks: l.tasks.Load()}}, nil
}

// An update waits for a task only the agent's process tells of, as one the
// Node cannot read off the transcript, and counts its session once.
func TestTasksAProcessListsHoldAnUpdate(t *testing.T) {
	l := &listing{}
	f := newFixtureWith(t, func(g *gate) Agent { l.gate = g; return l })
	create(f)
	if n := f.app.taskedOf(f.ctx, "gate"); n != 0 {
		t.Fatalf("%d with none", n)
	}
	l.tasks.Store(true)
	shown := map[string]struct{}{}
	if n := f.app.taskedOf(f.ctx, "gate"); n != 1 {
		t.Fatalf("%d listed", n)
	}
	shown[sid] = struct{}{}
	f.app.tasked.Store(&shown)
	if n := f.app.taskedOf(f.ctx, "gate"); n != 1 {
		t.Fatalf("%d listed and shown", n)
	}
	if n := f.app.taskedOf(f.ctx, "other"); n != 0 {
		t.Fatalf("%d of another agent", n)
	}
}
