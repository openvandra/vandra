package claude

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Bowl42/vandra/internal/app"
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

// Each request of a conversation has the model read what it read for the
// one before, then more, as its prompt cache needs: beside a subagent of
// the same session that opens as it does, as Claude Code's open with the
// same context.
func TestEngineKeepsWhatTheModelReadsAcrossRequests(t *testing.T) {
	a := newEngine(t)
	log := filepath.Join(t.TempDir(), "requests")
	t.Setenv(fakeRequestsEnv, log)
	opening := user("<system-reminder>synthetic shared context</system-reminder>")
	main := []*apppb.BridgeItem{opening, user("main task: use the tool")}
	sub := []*apppb.BridgeItem{opening, user("subagent task")}
	step := func(items *[]*apppb.BridgeItem, next string) answer {
		got := serve(t, a, &apppb.BridgeTurn{Conversation: "c", Items: *items, Tools: echoTool})
		*items = append(*items, assistant(got.text))
		for _, c := range got.calls {
			*items = append(*items, call(c), result(c.GetId(), "echoed"))
		}
		if len(got.calls) == 0 {
			*items = append(*items, user(next))
		}
		return got
	}
	step(&main, "")
	step(&sub, "sub next")
	step(&main, "main next")
	step(&sub, "sub again")
	step(&sub, "sub last")
	step(&main, "main last")

	for marker, want := range map[string]int{"main task": 3, "subagent task": 3} {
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
	// Another session, or another caller naming the same session, sending
	// the same, is told it anew in a run of its own.
	for _, caller := range []app.BridgeCaller{{Node: "node-a", Session: "session-b"}, {Node: "node-b", Session: callerA.Session}} {
		serveAs(t, a, caller, &apppb.BridgeTurn{Conversation: "c", Items: main, Tools: echoTool})
		reads := readsOf(t, log, "main task")
		if last := reads[len(reads)-1]; len(last) != 1 || !strings.Contains(last[0], "<conversation_so_far>") {
			t.Fatalf("%+v went on in another's run: %q", caller, last)
		}
	}
}
