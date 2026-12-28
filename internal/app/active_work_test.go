package app

import (
	"context"
	"testing"
)

func TestActiveWorkReportsIdleBusyAndUncertain(t *testing.T) {
	ctx := context.Background()

	// Uninitialized background task state must report Known=false, not idle.
	a := &App{active: map[string]*turn{}}
	w := a.ActiveWork(ctx)
	if w.Known || len(w.UnknownReasons) == 0 {
		t.Fatalf("uninitialized ActiveWork = %+v, want Known=false with reason", w)
	}

	// Once tasked is initialized empty and nothing else is active, report idle.
	empty := map[string]struct{}{}
	a.tasked.Store(&empty)
	w = a.ActiveWork(ctx)
	if !w.Known || w.Turns != 0 || w.Background != 0 || w.Terminals != 0 || w.AgentOperations != 0 || w.Updating {
		t.Fatalf("idle ActiveWork = %+v, want Known=true and zero counts", w)
	}

	// Active turn, stepping, background tasks, terminals, and update reservation all show up.
	a.active["s1"] = &turn{}
	a.stepping = true
	a.updateReserved = true
	bg := map[string]struct{}{"s2": {}, "s3": {}}
	a.tasked.Store(&bg)
	a.terminalViewers.Store("s1", true)
	w = a.ActiveWork(ctx)
	if !w.Known || w.Turns != 2 || w.Background != 2 || w.Terminals != 1 || !w.Updating {
		t.Fatalf("busy ActiveWork = %+v, want Known=true Turns=2 Background=2 Terminals=1 Updating=true", w)
	}

	// Missing store when agent manager is present reports uncertain.
	a.mgr = &manager{}
	w = a.ActiveWork(ctx)
	if w.Known || len(w.UnknownReasons) == 0 {
		t.Fatalf("unavailable manager store ActiveWork = %+v, want Known=false", w)
	}
}
