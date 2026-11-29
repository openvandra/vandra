package codex

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bowl42/vandra/internal/app"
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
