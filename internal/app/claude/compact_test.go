package claude

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/openvandra/vandra/internal/app"
)

func TestCompactSendsCommand(t *testing.T) {
	h := newHarness(t)
	for i, permission := range []string{"plan", "acceptEdits"} {
		h.ref.Permission = permission
		if err := h.agent.Compact(ctx(t), h.ref, &recorder{h: h}); err != nil {
			t.Fatal(err)
		}
		if h.applied != i+1 {
			t.Fatalf("applied %d times", h.applied)
		}
		// Init, message start, compact boundary and result each show life.
		if n := h.alive.Load(); n != int64(4*(i+1)) {
			t.Fatalf("%d signs of life", n)
		}
		if len(h.bound) != 1 || h.bound[0] != native(app.SessionRef{ID: sid}) {
			t.Fatalf("bound %q", h.bound)
		}
		h.ref.Native = h.bound[0]
	}
	if tr := h.transcript(); !slices.Contains(tr, "user:/compact") {
		t.Fatalf("transcript %q", tr)
	}
	if log := h.logLines(); !slices.Contains(log, "set mode acceptEdits") {
		t.Fatalf("log %q", log)
	}
}

func TestCancelInterruptsCompact(t *testing.T) {
	h := newHarness(t)
	if _, err := h.turn(ctx(t), "slow-compact"); err != nil {
		t.Fatal(err)
	}
	h.ref.Native = h.bound[0]
	c, cancel := context.WithCancel(ctx(t))
	defer cancel()
	err := h.agent.Compact(c, h.ref, &cancelCompact{recorder: &recorder{h: h}, cancel: cancel})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if _, err := h.turn(ctx(t), "after"); err != nil {
		t.Fatalf("process unusable after interrupt: %v", err)
	}
	if log := h.logLines(); len(log) != 1 {
		t.Fatalf("process restarted after interrupt: %q", log)
	}
}

type cancelCompact struct {
	*recorder
	cancel context.CancelFunc
}

func (r *cancelCompact) Alive() {
	r.recorder.Alive()
	r.cancel()
}

func TestCompactWithInstructions(t *testing.T) {
	h := newHarness(t)
	if err := h.agent.CompactWithInstructions(ctx(t), h.ref, &recorder{h: h}, "keep decisions"); err != nil {
		t.Fatal(err)
	}
	if tr := h.transcript(); !slices.Contains(tr, "user:/compact keep decisions") {
		t.Fatalf("transcript %q", tr)
	}
}
