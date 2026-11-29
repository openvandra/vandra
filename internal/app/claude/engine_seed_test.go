package claude

import (
	"context"
	"os"
	"sync"
	"testing"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"github.com/Bowl42/vandra/internal/app/internal/bridgeconv"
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
	if _, err := a.store().open(a.Projects); err != nil {
		t.Fatal(err)
	}
	const id = "0f8fad5b-d9cb-469f-a165-70867728950e"
	record := `{"type":"user","sessionId":"` + id + `","message":{"content":"hello"}}` + "\n" +
		`{"type":"assistant","sessionId":"` + id + `","message":{"content":"hi"}}` + "\n"
	caller := app.BridgeCaller{Session: "s", Seed: func(context.Context) (*apppb.BridgeSeed, error) {
		return &apppb.BridgeSeed{Agent: "claude", Record: []byte(record), Whole: true}, nil
	}}
	turn := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{user("hello"), assistant("hi"), user("next")}}
	var mu sync.Mutex
	paths := map[string]bool{}
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			var conv bridgeconv.Conversation
			seed, ok := a.seedFrom(context.Background(), caller, &conv, turn)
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
