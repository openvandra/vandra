package claude

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/apppb"
)

// gatedRecords keeps records only once open is closed, as a slow link to
// the caller does.
type gatedRecords struct {
	app.RecordStore
	open chan struct{}
}

func (g gatedRecords) Keep(ctx context.Context, rec *apppb.BridgeRecord) error {
	select {
	case <-g.open:
	case <-ctx.Done():
		return ctx.Err()
	}
	return g.RecordStore.Keep(ctx, rec)
}

// An answer that ends a turn reaches its caller whole, stop and all,
// while its record is still on its way: a record slow to keep, or never
// kept, does not cut the answer off. The record still comes after.
func TestEngineTellsTheStopBeforeKeepingTheRecord(t *testing.T) {
	a := newEngine(t)
	k := newKeeper(t)
	caller := k.caller(callerA)
	open := make(chan struct{})
	caller.Records = gatedRecords{caller.Records, open}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	stopped := make(chan answer, 1)
	served := make(chan error, 1)
	go func() {
		var got answer
		served <- a.Serve(ctx, caller, nil, &apppb.BridgeTurn{Conversation: "c", Items: []*apppb.BridgeItem{user("hello")}}, func(e *apppb.BridgeEvent) error {
			switch k := e.GetKind().(type) {
			case *apppb.BridgeEvent_Text:
				got.text += k.Text
			case *apppb.BridgeEvent_Stop:
				got.stop = k.Stop.GetReason()
				stopped <- got
			}
			return nil
		})
	}()
	select {
	case got := <-stopped:
		if got.text != "message 1" || got.stop != apppb.BridgeStopReason_BRIDGE_STOP_REASON_END {
			t.Fatalf("answer: %+v", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the answer's stop waited on its record being kept")
	}
	close(open)
	if err := <-served; err != nil {
		t.Fatal(err)
	}
	heads, err := k.caller(callerA).Records.Recall(ctx, &apppb.BridgeRecall{})
	if err != nil || len(heads.GetRecords()) != 1 {
		t.Fatalf("records kept: %v, %v", heads, err)
	}
}

// A request its caller gives up on mid-answer ends its run, and leaves
// the record kept before it as it was: the conversation goes on from it,
// the model reading what it read before.
func TestEngineGoesOnFromTheRecordAfterAnAnswerGivenUp(t *testing.T) {
	a := newEngine(t)
	log := filepath.Join(t.TempDir(), "requests")
	t.Setenv(fakeRequestsEnv, log)
	k := newKeeper(t)
	items := []*apppb.BridgeItem{user("hello")}
	first := serveAs(t, a, k.caller(callerA), &apppb.BridgeTurn{Conversation: "c", Items: items})
	items = append(items, assistant(first.text))

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	given := make(chan struct{})
	var once bool
	err := a.Serve(ctx, k.caller(callerA), nil, &apppb.BridgeTurn{Conversation: "c", Items: append(items, user("answer slowly"))}, func(e *apppb.BridgeEvent) error {
		if e.GetText() != "" && !once {
			once = true
			close(given)
			cancel()
		}
		return nil
	})
	select {
	case <-given:
	default:
		t.Fatalf("the slow answer never started: %v", err)
	}
	if err == nil {
		t.Fatal("an answer given up on ended as if answered")
	}

	next := serveAs(t, a, k.caller(callerA), &apppb.BridgeTurn{Conversation: "c", Items: append(items, user("and now"))})
	if next.stop != apppb.BridgeStopReason_BRIDGE_STOP_REASON_END {
		t.Fatalf("next answer: %+v", next)
	}
	reads := readsOf(t, log, "hello")
	if len(reads) != 2 {
		t.Fatalf("model reads: %q", reads)
	}
	if len(reads[1]) <= len(reads[0]) || !equalPrefix(reads[1], reads[0]) {
		t.Fatalf("the conversation did not go on from its record:\n%q\n%q", reads[0], reads[1])
	}
}

func equalPrefix(s, prefix []string) bool {
	for i, p := range prefix {
		if s[i] != p {
			return false
		}
	}
	return true
}
