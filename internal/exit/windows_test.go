package exit

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/bridge"
)

func window(w *Windows, agent, provider, model string) int64 {
	for _, e := range w.of(agent) {
		if e.GetProvider() == provider && e.GetModel() == model {
			return e.GetWindow()
		}
	}
	return 0
}

// An Exit that restarts still lists the windows its engines reported, and
// the latest report is what it keeps.
func TestWindowsKeptAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "windows.json")
	var before Windows
	before.Keep(path)
	before.Learn("claude", "", "synthetic-a", 200_000)
	before.Learn("claude", "", "synthetic-a", 1_000_000)
	before.Learn("codex", "endpoint", "synthetic-b", 400_000)

	var after Windows
	after.Keep(path)
	if got := window(&after, "claude", "", "synthetic-a"); got != 1_000_000 {
		t.Fatalf("claude window after restart = %d", got)
	}
	if got := window(&after, "codex", "endpoint", "synthetic-b"); got != 400_000 {
		t.Fatalf("codex window after restart = %d", got)
	}
}

// A file that cannot be read leaves the Exit running with no windows, and
// what it learns next replaces the file.
func TestWindowsCorruptFileIgnored(t *testing.T) {
	path := filepath.Join(t.TempDir(), "windows.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	var w Windows
	w.Keep(path)
	if got := w.of("claude"); len(got) != 0 {
		t.Fatalf("windows from a corrupt file: %v", got)
	}
	w.Learn("claude", "", "synthetic-a", 200_000)
	var again Windows
	again.Keep(path)
	if got := window(&again, "claude", "", "synthetic-a"); got != 200_000 {
		t.Fatalf("window after rewrite = %d", got)
	}
}

// A prompt too long is a report of the window too: one that shrank, as
// when the lender's plan changed, is corrected by the failure itself.
func TestTooLongLowersWindow(t *testing.T) {
	var w Windows
	w.Keep(filepath.Join(t.TempDir(), "windows.json"))
	learn := func(ev *apppb.BridgeEvent) {
		w.Learn("claude", "", "synthetic-a", reportedWindow(ev))
	}
	learn(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Usage{Usage: &apppb.BridgeUsage{ContextWindow: 1_000_000}}})
	learn(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Error{Error: bridge.TooLong(250_000, 200_000)}})
	if got := window(&w, "claude", "", "synthetic-a"); got != 200_000 {
		t.Fatalf("window after a too-long failure = %d", got)
	}
	// An engine that gives only the words is read for the number.
	learn(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Error{Error: &apppb.BridgeError{
		Reason:  apppb.BridgeErrorReason_BRIDGE_ERROR_REASON_CONTEXT_LENGTH,
		Message: "prompt is too long: 190000 tokens > 180000 maximum"}}})
	if got := window(&w, "claude", "", "synthetic-a"); got != 180_000 {
		t.Fatalf("window after a worded too-long failure = %d", got)
	}
}

// When an agent on the Exit signs in with another account or plan, the
// windows learned under the old one are dropped, the other agents' kept,
// even across a restart.
func TestSignInChangeDropsWindows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "windows.json")
	var w Windows
	w.Keep(path)
	pro := &apppb.AgentAccount{Label: "Synthetic Pro", Email: "a@example.invalid"}
	w.SignedIn("claude", pro)
	w.Learn("claude", "", "synthetic-a", 200_000)
	w.Learn("codex", "", "synthetic-b", 400_000)
	w.SignedIn("claude", pro)
	if got := window(&w, "claude", "", "synthetic-a"); got != 200_000 {
		t.Fatalf("window dropped with the same sign-in: %d", got)
	}

	var after Windows
	after.Keep(path)
	after.SignedIn("claude", &apppb.AgentAccount{Label: "Synthetic Max", Email: "a@example.invalid"})
	if got := window(&after, "claude", "", "synthetic-a"); got != 0 {
		t.Fatalf("window kept after the plan changed: %d", got)
	}
	if got := window(&after, "codex", "", "synthetic-b"); got != 400_000 {
		t.Fatalf("another agent's window = %d", got)
	}
}
