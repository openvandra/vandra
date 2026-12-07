package claude

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/recordstore"
	"github.com/Bowl42/vandra/internal/apppb"
)

// readsOf are the requests the fake's model read that hold marker, in
// order.
func readsOf(t *testing.T, log, marker string) [][]string {
	t.Helper()
	f, err := os.Open(log)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	var reads [][]string
	lines := bufio.NewScanner(f)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		var read []string
		if err := json.Unmarshal(lines.Bytes(), &read); err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(read, func(m string) bool { return strings.Contains(m, marker) }) {
			reads = append(reads, read)
		}
	}
	return reads
}

// keeper keeps a caller's records as its Node does.
type keeper struct{ store *recordstore.Store }

func newKeeper(t *testing.T) keeper {
	return keeper{store: &recordstore.Store{Root: t.TempDir()}}
}

// caller is c with the records it keeps of conversation "c".
func (k keeper) caller(c app.BridgeCaller) app.BridgeCaller {
	c.Records = k.store.For(c.Session, "claude", "c")
	return c
}

// Each request of a conversation has the model read what it read for the
// one before, then more, as its prompt cache needs: beside a subagent of
// the same session that opens as it does, as Claude Code's open with the
// same context, across its run ending to make room, across the engine
// ending altogether, as an Exit restarting does, and across the caller
// going to another engine, on another machine, and back: each goes on
// from the record the caller keeps.
func TestEngineKeepsWhatTheModelReadsAcrossRequestsAndResumes(t *testing.T) {
	a := newEngine(t)
	// One run at a time: each conversation's request ends the other's.
	a.bridgeRuns().Max = 1
	log := filepath.Join(t.TempDir(), "requests")
	t.Setenv(fakeRequestsEnv, log)
	k := newKeeper(t)
	opening := user("<system-reminder>synthetic shared context</system-reminder>")
	main := []*apppb.BridgeItem{opening, user("main task: use the tool")}
	sub := []*apppb.BridgeItem{opening, user("subagent task")}
	// Each engine its own machine: its own engine folder and projects.
	projects := map[*Agent]string{a: a.Projects}
	step := func(e *Agent, items *[]*apppb.BridgeItem, next string) answer {
		t.Setenv(fakeProjectsEnv, projects[e])
		got := serveAs(t, e, k.caller(callerA), &apppb.BridgeTurn{Conversation: "c", Items: *items, Tools: echoTool})
		*items = append(*items, assistant(got.text))
		for _, c := range got.calls {
			*items = append(*items, call(c), result(c.GetId(), "echoed"))
		}
		if len(got.calls) == 0 {
			*items = append(*items, user(next))
		}
		return got
	}
	step(a, &main, "")
	step(a, &main, "main next")
	step(a, &sub, "sub next")
	// Resumed, its Claude Code has had the message it had before.
	if got := step(a, &main, "main again"); got.text != "message 2" {
		t.Fatalf("resumed main conversation: %+v", got)
	}
	step(a, &sub, "sub again")
	// The engine ends, as an Exit restarting does, keeping nothing.
	a.closeAllRuns()
	if _, err := os.Stat(a.Engine); !os.IsNotExist(err) {
		t.Fatalf("engine sessions outlived it: %v", err)
	}
	a = &Agent{Command: a.Command, Projects: a.Projects, Engine: a.Engine}
	t.Cleanup(a.Close)
	projects[a] = a.Projects
	if got := step(a, &main, "main on"); got.text != "message 3" {
		t.Fatalf("main conversation after the engine ended: %+v", got)
	}
	b := &Agent{Command: a.Command, Projects: t.TempDir(), Engine: t.TempDir()}
	t.Cleanup(b.Close)
	projects[b] = b.Projects
	if got := step(b, &main, "main back"); got.text != "message 4" {
		t.Fatalf("main conversation on another engine: %+v", got)
	}
	// Back where its run went no further.
	if got := step(a, &main, "main last"); got.text != "message 5" {
		t.Fatalf("main conversation back on the first engine: %+v", got)
	}
	for marker, want := range map[string]int{"main task": 6, "subagent task": 2} {
		reads := readsOf(t, log, marker)
		if len(reads) != want {
			t.Fatalf("%s: %d model requests, want %d: %q", marker, len(reads), want, reads)
		}
		for i := 1; i < len(reads); i++ {
			prev, cur := reads[i-1], reads[i]
			if len(cur) <= len(prev) || !slices.Equal(cur[:len(prev)], prev) {
				t.Fatalf("%s: request %d does not go on from the one before:\n%q\n%q", marker, i, prev, cur)
			}
		}
	}

	// A record not as Claude Code writes it is not resumed: the
	// conversation is told anew.
	a.closeAllRuns()
	b.closeAllRuns()
	t.Setenv(fakeProjectsEnv, a.Projects)
	data, err := filepath.Glob(filepath.Join(k.store.Root, "*", "*", "*.data"))
	if err != nil || len(data) != 2 {
		t.Fatalf("records kept: %v, %v", data, err)
	}
	for _, path := range data {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		// Another folder, the record the same length.
		b = bytes.ReplaceAll(b, []byte("vandra-engine/"), []byte("vandra-other0/"))
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	serveAs(t, a, k.caller(callerA), &apppb.BridgeTurn{Conversation: "c", Items: main, Tools: echoTool})
	reads := readsOf(t, log, "main task")
	if last := reads[len(reads)-1]; len(last) != 1 || !strings.Contains(last[0], "<conversation_so_far>") {
		t.Fatalf("a record naming another folder resumed: %q", last)
	}
}
