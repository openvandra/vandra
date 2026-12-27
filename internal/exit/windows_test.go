package exit

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"
	"testing/synctest"

	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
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
	path := filepath.Join(t.TempDir(), "exit.db")
	var before Windows
	keepWindows(t, &before, path)
	before.Learn("claude", "", "synthetic-a", 200_000)
	before.Learn("claude", "", "synthetic-a", 1_000_000)
	before.Learn("codex", "endpoint", "synthetic-b", 400_000)

	var after Windows
	keepWindows(t, &after, path)
	if got := window(&after, "claude", "", "synthetic-a"); got != 1_000_000 {
		t.Fatalf("claude window after restart = %d", got)
	}
	if got := window(&after, "codex", "endpoint", "synthetic-b"); got != 400_000 {
		t.Fatalf("codex window after restart = %d", got)
	}
}

// A prompt too long is a report of the window too: one that shrank, as
// when the lender's plan changed, is corrected by the failure itself.
func TestTooLongLowersWindow(t *testing.T) {
	var w Windows
	keepWindows(t, &w, filepath.Join(t.TempDir(), "exit.db"))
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
	path := filepath.Join(t.TempDir(), "exit.db")
	var w Windows
	keepWindows(t, &w, path)
	pro := AccountDigest(&apppb.AgentAccount{Label: "Synthetic Pro", Email: "a@example.invalid"})
	w.SignedIn("claude", pro)
	w.Learn("claude", "", "synthetic-a", 200_000)
	w.Learn("codex", "", "synthetic-b", 400_000)
	w.SignedIn("claude", pro)
	if got := window(&w, "claude", "", "synthetic-a"); got != 200_000 {
		t.Fatalf("window dropped with the same sign-in: %d", got)
	}

	var after Windows
	keepWindows(t, &after, path)
	after.SignedIn("claude", AccountDigest(&apppb.AgentAccount{Label: "Synthetic Max", Email: "a@example.invalid"}))
	if got := window(&after, "claude", "", "synthetic-a"); got != 0 {
		t.Fatalf("window kept after the plan changed: %d", got)
	}
	if got := window(&after, "codex", "", "synthetic-b"); got != 400_000 {
		t.Fatalf("another agent's window = %d", got)
	}
}

func keepWindows(t *testing.T, w *Windows, path string) {
	t.Helper()
	db, err := OpenDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err = w.Keep(db); err != nil {
		t.Fatal(err)
	}
}

func TestCatalogScopesLearnedWindows(t *testing.T) {
	w := &Windows{}
	for _, name := range []string{"", "alias", "canonical", privateTurnText} {
		w.Learn("agent", "", name, 100)
	}
	w.Learn("agent", "provider", "alias", 100)
	e := &apppb.Engine{Agent: "agent"}
	if len(w.listed(e)) != 1 || len(w.of("agent")) != 5 {
		t.Fatal("pruned before discovery")
	}
	e.Catalog = []*apppb.Model{{Id: "alias", Resolved: "canonical"}}
	e.Providers = []*apppb.EngineProvider{{Id: "provider"}}
	if len(w.listed(e)) != 3 || len(w.of("agent")) != 4 {
		t.Fatal("used personal models before the provider listed its own")
	}
	e.Providers[0].Models = []string{"other"}
	if len(w.listed(e)) != 3 || len(w.of("agent")) != 3 {
		t.Fatal("wrong catalog")
	}
}

type stalledWindowLog struct {
	slog.Handler
	counts  chan uint64
	release chan struct{}
}

func (h stalledWindowLog) Handle(_ context.Context, r slog.Record) error {
	if r.Message != "Exit model windows not kept" {
		return nil
	}
	var count uint64
	r.Attrs(func(a slog.Attr) bool {
		if a.Key == "count" {
			count = a.Value.Uint64()
		}
		return true
	})
	h.counts <- count
	<-h.release
	return nil
}

func TestWindowSaveFailuresShareOneWriter(t *testing.T) {
	db, err := OpenDatabase(filepath.Join(t.TempDir(), "exit.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		const burst = 64
		h := stalledWindowLog{slog.Default().Handler(), make(chan uint64, burst+1), make(chan struct{})}
		defer slog.SetDefault(slog.Default())
		slog.SetDefault(slog.New(bridge.FilterDiagnostics(h)))

		// A failed account change is retried on every probe.
		w := Windows{database: db}
		fail := func() {
			if w.SignedIn("gate", "synthetic") {
				t.Error("saved to a closed database")
			}
		}
		fail()
		synctest.Wait()
		if len(h.counts) != 1 {
			t.Error("missing initial window failure")
		}
		for range burst {
			fail()
		}
		synctest.Wait()
		// Each call to Handle stays blocked in its own goroutine.
		blocked := len(h.counts)
		close(h.release)
		synctest.Wait()
		if blocked != 1 {
			t.Errorf("blocked log writers = %d, want 1", blocked)
		}
		if len(h.counts) != 2 || <-h.counts != 1 || <-h.counts != burst {
			t.Errorf("want the initial failure and one report of %d more", burst)
		}
	})
}
