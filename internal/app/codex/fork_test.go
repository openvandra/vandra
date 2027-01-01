package codex

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app"
)

// writeRollout writes a synthetic rollout of thread id: a session_meta
// record, forked when from is set, then user messages with the given
// ordinals.
func writeRollout(t *testing.T, home, id, from string, at int, ordinals ...int) string {
	t.Helper()
	dir := filepath.Join(home, "sessions", "2026", "01", "02")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	fork := ""
	if from != "" {
		fork = fmt.Sprintf(`,"forked_from_id":%q,"forked_from_ordinal_exclusive":%d`, from, at)
	}
	lines := []string{fmt.Sprintf(`{"timestamp":"t","ordinal":%d,"type":"session_meta","payload":{"id":%q%s,"base_instructions":{"text":"%s"}}}`, at, id, fork, strings.Repeat("x", 5000))}
	for _, o := range ordinals {
		item := fmt.Sprintf(`{"type":"UserMessage","id":"%s-%d","content":[{"type":"text","text":"%d"}]}`, id, o, o)
		lines = append(lines, strings.Replace(completedLine(item), `"ordinal":8`, fmt.Sprintf(`"ordinal":%d`, o), 1))
	}
	path := filepath.Join(dir, "rollout-2026-01-02T00-00-00-"+id+".jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// items projects the given parts and file as the transcript index would.
func items(t *testing.T, a *Agent, tr app.Transcript) []string {
	t.Helper()
	var out []string
	read := func(path string, size int64) {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if size >= 0 {
			b = b[:size]
		}
		for _, l := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
			its, _ := a.Project([]byte(l))
			for _, it := range its {
				out = append(out, show(it))
			}
		}
	}
	for _, p := range tr.Copied {
		read(p.Path, p.Size)
	}
	read(tr.Path, -1)
	return out
}

func TestForkTranscriptStartsInTheOriginals(t *testing.T) {
	a := &Agent{Home: t.TempDir()}
	writeRollout(t, a.Home, "grand", "", 0, 1, 2, 3)
	// parent forked grand after ordinal 2; its own records follow.
	writeRollout(t, a.Home, "parent", "grand", 3, 4, 5)
	writeRollout(t, a.Home, "child", "parent", 5, 6)
	// early forked parent before its own records: it copies only grand.
	writeRollout(t, a.Home, "early", "parent", 2, 7)

	for _, tc := range []struct{ thread, want string }{
		{"grand", "user:1|user:2|user:3"},
		{"parent", "user:1|user:2|user:4|user:5"},
		{"child", "user:1|user:2|user:4|user:6"},
		{"early", "user:1|user:7"},
	} {
		tr := a.Transcript(app.SessionRef{Native: tc.thread})
		if got := strings.Join(items(t, a, tr), "|"); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.thread, got, tc.want)
		}
	}

	// An original that is gone, or a loop, ends the chain.
	writeRollout(t, a.Home, "orphan", "missing", 3, 4)
	writeRollout(t, a.Home, "loop", "loop", 9, 10)
	if tr := a.Transcript(app.SessionRef{Native: "orphan"}); len(tr.Copied) != 0 {
		t.Fatalf("orphan copies %v", tr.Copied)
	}
	if tr := a.Transcript(app.SessionRef{Native: "loop"}); len(tr.Copied) != maxForks {
		t.Fatalf("loop copies %d parts", len(tr.Copied))
	}
}

func TestCheckForkRefusesItemsOutsideCurrentThreadSegment(t *testing.T) {
	a := &Agent{Home: t.TempDir()}
	writeRollout(t, a.Home, "prior-a", "", 0, 1, 2)
	writeRollout(t, a.Home, "parent-b", "", 0, 1, 2)
	writeRollout(t, a.Home, "current-b", "parent-b", 3, 4, 5)

	// Item in current thread B is allowed.
	if err := a.CheckFork(app.SessionRef{ForkFrom: "current-b", ForkAt: "current-b-4"}); err != nil {
		t.Fatalf("current segment item refused: %v", err)
	}
	// Item in B's copied fork parent is allowed.
	if err := a.CheckFork(app.SessionRef{ForkFrom: "current-b", ForkAt: "parent-b-1"}); err != nil {
		t.Fatalf("copied fork parent item refused: %v", err)
	}
	// Item from an earlier handoff segment A is refused with ErrForkPoint.
	if err := a.CheckFork(app.SessionRef{ForkFrom: "current-b", ForkAt: "prior-a-1"}); !errors.Is(err, app.ErrForkPoint) {
		t.Fatalf("expected ErrForkPoint for prior handoff item, got %v", err)
	}
	// Missing rollout for current thread B fails closed before rewind unbinds.
	if err := a.CheckFork(app.SessionRef{ForkFrom: "missing-b", ForkAt: "prior-a-1"}); !errors.Is(err, app.ErrForkPoint) {
		t.Fatalf("expected ErrForkPoint when current rollout is missing, got %v", err)
	}
	// Non-unique rollout path for B (two matching files) also fails closed.
	p1 := writeRollout(t, a.Home, "dup-b", "", 0, 1)
	altDir := filepath.Join(a.Home, "sessions", "2026", "01", "03")
	if err := os.MkdirAll(altDir, 0o700); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(p1)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(altDir, "rollout-2026-01-03T00-00-00-dup-b.jsonl"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.CheckFork(app.SessionRef{ForkFrom: "dup-b", ForkAt: "prior-a-1"}); !errors.Is(err, app.ErrForkPoint) {
		t.Fatalf("expected ErrForkPoint when rollout path is non-unique (prior item), got %v", err)
	}
	if err := a.CheckFork(app.SessionRef{ForkFrom: "dup-b", ForkAt: "dup-b-1"}); !errors.Is(err, app.ErrForkPoint) {
		t.Fatalf("expected ErrForkPoint when rollout path is non-unique (same-segment item), got %v", err)
	}

	// Unique filename matching spoof-b whose session_meta.payload.id belongs to
	// prior-a (even though it contains item X): TranscriptPath must not cache it,
	// savedProvider must not trust it, and CheckFork must reject it before unbind.
	spoofDir := filepath.Join(a.Home, "sessions", "2026", "01", "02")
	spoofMeta, err := json.Marshal(map[string]any{
		"timestamp": "t",
		"ordinal":   0,
		"type":      "session_meta",
		"payload":   map[string]any{"id": "prior-a", "model_provider": "vandra-spoof-12345678"},
	})
	if err != nil {
		t.Fatal(err)
	}
	spoofLines := []string{
		string(spoofMeta),
		completedLine(`{"type":"UserMessage","id":"item-x","content":[{"type":"text","text":"hi"}]}`),
	}
	if err := os.WriteFile(filepath.Join(spoofDir, "rollout-2026-01-02T00-00-00-spoof-b.jsonl"), []byte(strings.Join(spoofLines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := a.TranscriptPath(app.SessionRef{Native: "spoof-b"}); !strings.HasSuffix(got, filepath.Join("sessions", "none")) {
		t.Fatalf("mismatched rollout returned path %q", got)
	}
	if got := a.savedProvider("spoof-b"); got != "" {
		t.Fatalf("savedProvider trusted mismatched rollout: %q", got)
	}
	a.mu.Lock()
	cachedSpoof := a.paths["spoof-b"]
	a.mu.Unlock()
	if cachedSpoof != "" {
		t.Fatalf("mismatched rollout was cached in a.paths: %q", cachedSpoof)
	}
	if err := a.CheckFork(app.SessionRef{ForkFrom: "spoof-b", ForkAt: "item-x"}); !errors.Is(err, app.ErrForkPoint) {
		t.Fatalf("expected ErrForkPoint for mismatched session_meta rollout, got %v", err)
	}

	// After a valid rollout path is cached in a.paths, adding a second rollout
	// file for the same thread id must cause CheckFork to re-check uniqueness
	// and fail closed with ErrForkPoint.
	cachedPath := writeRollout(t, a.Home, "cached-b", "", 0, 1)
	if got := a.TranscriptPath(app.SessionRef{Native: "cached-b"}); got != cachedPath {
		t.Fatalf("TranscriptPath(cached-b) = %q, want %q", got, cachedPath)
	}
	if err := a.CheckFork(app.SessionRef{ForkFrom: "cached-b", ForkAt: "cached-b-1"}); err != nil {
		t.Fatalf("valid cached rollout refused: %v", err)
	}
	cbBytes, err := os.ReadFile(cachedPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(altDir, "rollout-2026-01-03T00-00-00-cached-b.jsonl"), cbBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.CheckFork(app.SessionRef{ForkFrom: "cached-b", ForkAt: "cached-b-1"}); !errors.Is(err, app.ErrForkPoint) {
		t.Fatalf("expected ErrForkPoint after duplicate rollout appeared for cached thread, got %v", err)
	}
}

func TestCardServerOnlyForEligibleThreadsMissingTheTool(t *testing.T) {
	a, _ := newServer(t)
	cards := []app.Tool{{Name: "ui_show"}}
	path := writeRollout(t, a.Home, "old", "", 0)
	for _, tc := range []struct {
		name  string
		tools []app.Tool
		saved string
		want  bool
	}{
		{"guest", nil, `[]`, false},
		{"old", cards, `[{"name":"vandra","tools":[{"name":"session_list"}]}]`, true},
		{"current", cards, `[{"name":"vandra","tools":[{"name":"ui_show"}]}]`, false},
	} {
		line := `{"type":"session_meta","payload":{"id":"old","dynamic_tools":` + tc.saved + `}}`
		if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
		config := map[string]any{}
		a.addCardServer(config, "old", tc.tools)
		if _, ok := config["mcp_servers.vandra_cards"]; ok != tc.want {
			t.Errorf("%s: card server present = %v", tc.name, ok)
		}
	}
}
