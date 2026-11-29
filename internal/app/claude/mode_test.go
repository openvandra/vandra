package claude

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestTurnRunsInTheChosenModeAndConfirmsIt(t *testing.T) {
	h := newHarness(t)
	h.ref.Permission = "plan"
	if _, err := h.turn(ctx(t), "hi"); err != nil {
		t.Fatal(err)
	}
	if args := h.logLines()[0]; !strings.Contains(args, "--permission-mode plan --allow-dangerously-skip-permissions") {
		t.Fatalf("args %s", args)
	}
	if h.applied != 1 || len(h.moved) != 0 {
		t.Fatalf("applied %d, moved %q", h.applied, h.moved)
	}
}

// A process kept between turns is switched before the next prompt.
func TestModeChangedBetweenTurns(t *testing.T) {
	h := newHarness(t)
	if _, err := h.turn(ctx(t), "hi"); err != nil {
		t.Fatal(err)
	}
	h.ref.Permission = "acceptEdits"
	if _, err := h.turn(ctx(t), "hi"); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(h.logLines(), "set mode acceptEdits") || h.applied != 2 || len(h.moved) != 0 {
		t.Fatalf("log %q, applied %d, moved %q", h.logLines(), h.applied, h.moved)
	}
}

// Claude Code reporting a mode Vandra did not choose, as managed settings
// could make it, ends the turn before anything runs under it.
func TestModeChosenElsewhereFailsTheTurn(t *testing.T) {
	h := newHarness(t)
	if _, err := h.turn(ctx(t), "managed"); err == nil || !strings.Contains(err.Error(), `permission mode "bypassPermissions"`) {
		t.Fatalf("got %v", err)
	}
	if _, err := h.turn(ctx(t), "no-mode"); err == nil || !strings.Contains(err.Error(), `permission mode ""`) {
		t.Fatalf("unreported mode: %v", err)
	}
	if h.applied != 0 {
		t.Fatalf("applied %d", h.applied)
	}
	if _, err := h.turn(ctx(t), "hi"); err != nil {
		t.Fatalf("no restart: %v", err)
	}
}

func TestSetPermissionWithinATurn(t *testing.T) {
	h := newHarness(t)
	if err := h.agent.SetPermission(ctx(t), h.ref); !errors.Is(err, errNoTurn) {
		t.Fatalf("idle: %v", err)
	}
	c, cancel := context.WithCancel(ctx(t))
	errc := make(chan error, 1)
	go func() { _, err := h.turn(c, "hang"); errc <- err }()
	full := h.ref
	full.Permission = "bypassPermissions"
	for {
		err := h.agent.SetPermission(ctx(t), full)
		if err == nil {
			break
		}
		if !errors.Is(err, errNoTurn) {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	if err := <-errc; !errors.Is(err, context.Canceled) {
		t.Fatalf("turn: %v", err)
	}
	// Claude Code's report of the switch is not taken for a move of its own.
	if !slices.Contains(h.logLines(), "set mode bypassPermissions") || len(h.moved) != 0 {
		t.Fatalf("log %q, moved %q", h.logLines(), h.moved)
	}
}

// A switch at the very start of a turn is confirmed before Claude Code's
// report of the mode the turn started in is read; that report still holds.
func TestSwitchBeforeTheTurnReportsItsMode(t *testing.T) {
	h := newHarness(t)
	errc := make(chan error, 1)
	go func() { _, err := h.turn(ctx(t), "late-init"); errc <- err }()
	for !slices.Contains(h.logLines(), "started in default") {
		time.Sleep(time.Millisecond)
	}
	full := h.ref
	full.Permission = "bypassPermissions"
	if err := h.agent.SetPermission(ctx(t), full); err != nil {
		t.Fatal(err)
	}
	if err := <-errc; err != nil {
		t.Fatalf("turn: %v", err)
	}
}

func TestApprovedPlanMovesTheLevel(t *testing.T) {
	h := newHarness(t)
	h.ref.Permission = "plan"
	if _, err := h.turn(ctx(t), "approve-plan"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(h.moved, []string{"default"}) {
		t.Fatalf("moved %q", h.moved)
	}
	// Now in the mode it moved to, a turn at that level needs no switch.
	h.ref.Permission = "default"
	if _, err := h.turn(ctx(t), "hi"); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(h.logLines(), "set mode default") {
		t.Fatalf("log %q", h.logLines())
	}
}
