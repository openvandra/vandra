package claude

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

func TestRewindRefusesWorkCarriedFromAnEarlierNode(t *testing.T) {
	retireAt(t, time.Hour, time.Hour)
	h := heldHarness(t)
	h.agent.PruneAround(known(true))
	if _, err := h.turn(ctx(t), "original"); err != nil {
		t.Fatal(err)
	}
	h.ref.Native = native(h.ref)
	h.agent.Detach()
	next := h.nextNode()
	// Even before adoption, the holder's work must not be discarded.
	if err := next.PrepareRewind(h.ref); !errors.Is(err, errCarriesWork) {
		t.Fatalf("before adoption: %v", err)
	}
	next.Woken(func(string) {})
	if err := next.PrepareRewind(h.ref); !errors.Is(err, errCarriesWork) {
		t.Fatalf("after adoption: %v", err)
	}
	// The process's native identity survives the holder, and a turn of
	// another conversation cannot take its carried process.
	other := h.ref
	other.Native = native(app.SessionRef{ID: sid, Rewinds: 1})
	if err := next.Turn(ctx(t), other, app.Prompt{Text: "wrong conversation"}, &recorder{h: h}); !errors.Is(err, errCarriesWork) {
		t.Fatalf("another conversation: %v", err)
	}
	if !aliveProc(next, sid) || h.launches() != 1 {
		t.Fatal("replaced the carried process")
	}
	// Stop remains the explicit way to end that work.
	if err := next.StopSession(ctx(t), h.ref); err != nil {
		t.Fatal(err)
	}
	if err := next.PrepareRewind(h.ref); err != nil {
		t.Fatalf("after Stop: %v", err)
	}
}

func TestRewindRetiresAProcessStartedAtRestAndPreservesItsTranscript(t *testing.T) {
	h := heldHarness(t)
	if _, err := h.turn(ctx(t), "original"); err != nil {
		t.Fatal(err)
	}
	h.ref.Native = native(h.ref)
	original := h.ref
	if err := h.agent.StopSession(ctx(t), h.ref); err != nil {
		t.Fatal(err)
	}
	if err := h.agent.StartSession(ctx(t), h.ref); err != nil {
		t.Fatal(err)
	}
	if err := h.agent.PrepareRewind(h.ref); err != nil {
		t.Fatal(err)
	}
	if aliveProc(h.agent, sid) {
		t.Fatal("kept the old conversation's process")
	}
	before := h.transcriptOf(original)
	h.ref.Native, h.ref.ForkFrom, h.ref.Rewinds = "", original.Native, 1
	if _, err := h.turn(ctx(t), "edited"); err != nil {
		t.Fatal(err)
	}
	if after := h.transcriptOf(original); !slices.Equal(before, after) {
		t.Fatalf("old transcript changed: %q -> %q", before, after)
	}
	if h.launches() != 3 {
		t.Fatalf("launched %d processes", h.launches())
	}
}
