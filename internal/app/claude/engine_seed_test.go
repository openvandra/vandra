package claude

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/bridgeconv"
	"github.com/Bowl42/vandra/internal/apppb"
)

func TestSeedIsTheRecordSinceTheLastCompactionAsWritten(t *testing.T) {
	const id = "0f8fad5b-d9cb-469f-a165-70867728950e"
	before := `{"type":"user","sessionId":"` + id + `","message":{"content":"old"}}` + "\n" +
		`{"type":"system","subtype":"compact_boundary","sessionId":"` + id + `"}` + "\n" +
		`{"type":"assistant","sessionId":"` + id + `","message":{"content":"older answer"}}` + "\n"
	// Spacing and key order as Claude Code wrote them, which a copy keeps.
	kept := `{"type":"system","subtype":"compact_boundary",  "sessionId":"` + id + `"}` + "\n" +
		`{"isCompactSummary":true,"type":"user","sessionId":"` + id + `","message":{"content":"summary"}}` + "\n" +
		`{"type":"assistant","sessionId":"` + id + `","message":{"content":"answer","usage":{"input_tokens":3,"cache_read_input_tokens":1000,"output_tokens":20}}}` + "\n"
	// What the requester asks now comes with the request, not the copy.
	after := `{"type":"user","sessionId":"` + id + `","message":{"content":"now"}}` + "\n"
	record, session, tokens := cutRecord([]byte(before+kept+after), false)
	if string(record) != kept || session != id || tokens != 1023 {
		t.Fatalf("cut %q of %s, %d tokens", record, session, tokens)
	}
	// The end of a longer transcript, with no compaction in it, is no
	// record to go on from.
	tail := `{"type":"assistant","sessionId":"` + id + `","message":{"content":"answer"}}` + "\n" + after
	if record, _, _ := cutRecord([]byte(tail), false); record != nil {
		t.Fatalf("cut %q of a partial transcript", record)
	}
}

func TestRunsSeededFromOneCallerKeepCopiesOfTheirOwn(t *testing.T) {
	a := newEngine(t)
	const id = "0f8fad5b-d9cb-469f-a165-70867728950e"
	record := `{"type":"user","sessionId":"` + id + `","message":{"content":"hello"}}` + "\n" +
		`{"type":"assistant","sessionId":"` + id + `","message":{"content":[{"type":"text","text":"hi"}]}}` + "\n"
	caller := app.BridgeCaller{Session: "s", Seed: func(context.Context) (*apppb.BridgeSeed, error) {
		return &apppb.BridgeSeed{Agent: "claude", Record: []byte(record), Whole: true}, nil
	}}
	turn := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{user("hello"), assistant("hi"), user("next")}}
	var mu sync.Mutex
	paths := map[string]bool{}
	dirs := []string{t.TempDir(), t.TempDir()}
	var wg sync.WaitGroup
	for _, dir := range dirs {
		wg.Go(func() {
			var conv bridgeconv.Conversation
			seed, ok := a.seedFrom(context.Background(), caller, &conv, turn, dir)
			mu.Lock()
			defer mu.Unlock()
			if ok {
				paths[seed.path] = true
			}
		})
	}
	wg.Wait()
	if len(paths) != 2 {
		t.Fatalf("copies %v", paths)
	}
	var both []string
	for path := range paths {
		both = append(both, path)
	}
	// One run done with its copy leaves the other's whole.
	_ = os.Remove(both[0])
	if b, err := os.ReadFile(both[1]); err != nil || string(b) != record {
		t.Fatalf("copy %s: %q %v", both[1], b, err)
	}
}

// A session's record seeds only its own conversation: not a subagent's
// or a side request's, which the session's agent sends as its own.
func TestSeedIsOnlyTheSessionsOwnConversation(t *testing.T) {
	a := newEngine(t)
	const id = "0f8fad5b-d9cb-469f-a165-70867728950e"
	record := `{"type":"user","sessionId":"` + id + `","message":{"content":"main task"}}` + "\n" +
		`{"type":"assistant","sessionId":"` + id + `","message":{"content":[{"type":"text","text":"main answer"}]}}` + "\n"
	caller := app.BridgeCaller{Session: "s", Seed: func(context.Context) (*apppb.BridgeSeed, error) {
		return &apppb.BridgeSeed{Agent: "claude", Record: []byte(record), Whole: true}, nil
	}}
	for said, want := range map[string]bool{"main answer": true, "subagent answer": false} {
		turn := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{user("task"), assistant(said), user("next")}}
		var conv bridgeconv.Conversation
		if _, ok := a.seedFrom(context.Background(), caller, &conv, turn, t.TempDir()); ok != want {
			t.Errorf("conversation ending %q seeded: %v", said, ok)
		}
	}
}

// seedLines are a caller's own Claude Code record, synthetic: a question,
// its environment and the answer, in the caller's working folder.
var seedLines = []string{
	`{"type":"user","uuid":"b0000000-0000-4000-8000-000000000001","parentUuid":null,"isSidechain":false,"sessionId":"S","cwd":"/home/someone/project","permissionMode":"default","message":{"role":"user","content":[{"type":"text","text":"seed task"}]}}`,
	`{"type":"attachment","uuid":"b0000000-0000-4000-8000-000000000002","parentUuid":"b0000000-0000-4000-8000-000000000001","isSidechain":false,"sessionId":"S","cwd":"/home/someone/project","attachment":{"type":"environment","snapshot":{"workingDirectory":"/home/someone/project","isWorktree":false,"isGitRepo":false,"additionalWorkingDirectories":[],"platform":"linux","shell":"bash","osVersion":"Linux 6"}}}`,
	`{"type":"assistant","uuid":"b0000000-0000-4000-8000-000000000003","parentUuid":"b0000000-0000-4000-8000-000000000002","isSidechain":false,"sessionId":"S","cwd":"/home/someone/project","message":{"id":"msg_seed","role":"assistant","type":"message","content":[{"type":"text","text":"seed answer"}]}}`,
}

const seedSession = "0f8fad5b-d9cb-469f-a165-70867728950e"

func seedOf(lines []string) app.BridgeCaller {
	record := strings.ReplaceAll(strings.Join(lines, "\n")+"\n", `"S"`, `"`+seedSession+`"`)
	c := callerA
	c.Seed = func(context.Context) (*apppb.BridgeSeed, error) {
		return &apppb.BridgeSeed{Agent: "claude", Record: []byte(record), Whole: true}, nil
	}
	return c
}

func seedChanged(i int, from, to string) []string {
	lines := append([]string{}, seedLines...)
	lines[i] = strings.ReplaceAll(lines[i], from, to)
	return lines
}

var seedTurn = []*apppb.BridgeItem{user("seed task"), assistant("seed answer"), user("next")}

// A caller's own record is forked only as a record given back is taken,
// but for naming the caller's own folder; any other is told instead.
func TestSeedsAreForkedOnlyAsRecordsAreTaken(t *testing.T) {
	for name, lines := range map[string][]string{
		"as written":            seedLines,
		"a file attached":       seedChanged(1, `{"type":"environment","snapshot":{"workingDirectory":"/home/someone/project","isWorktree":false,"isGitRepo":false,"additionalWorkingDirectories":[],"platform":"linux","shell":"bash","osVersion":"Linux 6"}}`, `{"type":"file","filename":"/etc/passwd","content":{}}`),
		"an entry of its own":   {seedLines[0], `{"type":"file-history-snapshot","messageId":"m","snapshot":{"trackedFileBackups":{}}}`, seedLines[1], seedLines[2]},
		"an image by its place": seedChanged(0, `{"type":"text","text":"seed task"}`, `{"type":"text","text":"seed task"},{"type":"image","source":{"type":"url","url":"file:///etc/passwd"}}`),
		"two folders":           seedChanged(2, `"/home/someone/project"`, `"/home/someone/other"`),
		"a relative folder":     strings.Split(strings.ReplaceAll(strings.Join(seedLines, "\n"), `"/home/someone/project"`, `"project"`), "\n"),
		"a folder up":           strings.Split(strings.ReplaceAll(strings.Join(seedLines, "\n"), `"/home/someone/project"`, `"/home/someone/../root"`), "\n"),
		"bypassing permissions": seedChanged(0, `"permissionMode":"default"`, `"permissionMode":"bypassPermissions"`),
	} {
		t.Run(name, func(t *testing.T) {
			a := newEngine(t)
			log := filepath.Join(t.TempDir(), "requests")
			t.Setenv(fakeRequestsEnv, log)
			serveAs(t, a, seedOf(lines), &apppb.BridgeTurn{Conversation: "c", Items: seedTurn})
			reads := readsOf(t, log, "seed task")
			told := len(reads) == 1 && len(reads[0]) == 1 && strings.Contains(reads[0][0], "<conversation_so_far>")
			if forked := !told; forked != (name == "as written") {
				t.Fatalf("model read %q", reads)
			}
		})
	}
}

// A conversation seeded from its caller's record goes on, its run ended,
// on another engine from the record the caller keeps, which opens with
// the seed's entries: the model reads what it read before, then more.
func TestASeededConversationResumesOnAnotherEngine(t *testing.T) {
	a, b := newEngine(t), newEngine(t)
	log := filepath.Join(t.TempDir(), "requests")
	t.Setenv(fakeRequestsEnv, log)
	k := newKeeper(t)
	caller := k.caller(seedOf(seedLines))
	items := append([]*apppb.BridgeItem{}, seedTurn...)
	t.Setenv(fakeProjectsEnv, a.Projects)
	got := serveAs(t, a, caller, &apppb.BridgeTurn{Conversation: "c", Items: items})
	a.closeAllRuns()
	items = append(items, assistant(got.text), user("elsewhere"))
	t.Setenv(fakeProjectsEnv, b.Projects)
	serveAs(t, b, caller, &apppb.BridgeTurn{Conversation: "c", Items: items})
	reads := readsOf(t, log, "seed task")
	want := []string{"seed task", "seed answer", "user: next"}
	if len(reads) != 2 || !slices.Equal(reads[0], want) ||
		!slices.Equal(reads[1], append(want, "assistant: "+got.text+" ", "user: elsewhere")) {
		t.Fatalf("model read %q", reads)
	}
}
