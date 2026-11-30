package claude

import (
	"strings"
	"testing"
)

// A stopped session's Claude Code ends; started again it resumes the same
// conversation, and the next turn takes that process rather than another.
func TestAStoppedSessionStartsAgainOnItsConversation(t *testing.T) {
	h := heldHarness(t)
	if _, err := h.turn(ctx(t), "one"); err != nil {
		t.Fatal(err)
	}
	h.ref.Native = native(h.ref)
	if err := h.agent.StopSession(ctx(t), h.ref); err != nil {
		t.Fatal(err)
	}
	if running, _ := h.agent.Processes(ctx(t)); len(running) != 0 {
		t.Fatalf("still running %v", running)
	}
	if err := h.agent.StartSession(ctx(t), h.ref); err != nil {
		t.Fatal(err)
	}
	if running, _ := h.agent.Processes(ctx(t)); len(running) != 1 {
		t.Fatalf("running %v", running)
	}
	if _, err := h.turn(ctx(t), "two"); err != nil {
		t.Fatal(err)
	}
	var launches []string
	for _, l := range h.logLines() {
		if strings.Contains(l, "--input-format") {
			launches = append(launches, l)
		}
	}
	if len(launches) != 2 || !strings.Contains(launches[1], "--resume="+h.ref.Native) {
		t.Fatalf("launches %q", launches)
	}
	if n := len(h.transcript()); n != 6 {
		t.Fatalf("transcript has %d items", n)
	}
}
