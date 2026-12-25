//go:build bridgereal

package claude

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/fakemodel"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestRealEngineReplaysThinkingOnlyRetry(t *testing.T) {
	for _, modelName := range []string{"opus", "claude-fable-5-2[1m]"} {
		t.Run(modelName, func(t *testing.T) { retryHistory(t, modelName) })
	}
}

func retryHistory(t *testing.T, modelName string) {
	var requests atomic.Int32
	var held atomic.Bool
	asked, release := make(chan struct{}), make(chan struct{})
	model := fakemodel.NewAnthropic(t, func(r fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
		if requests.Add(1) == 1 {
			return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Thinking("discarded reasoning")}}
		}
		if strings.Contains(r.LastUserText(), "slow continuation") && held.CompareAndSwap(false, true) {
			close(asked)
			<-release
		}
		return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Thinking("kept reasoning"), fakemodel.Text("ok")}}
	})
	a := nativeRealEngine(t, model.URL())
	turn := &apppb.BridgeTurn{Conversation: "retry", System: "BRIDGE_SYSTEM", Model: modelName, Items: []*apppb.BridgeItem{user("RETRY_HISTORY")}}
	nativeServe(t, a, callerA, turn)
	// Consecutive thinking deltas merge. Streaming clients concatenate the
	// signatures; buffered replies keep the last. Both carry discarded text.
	signature := "sig"
	if modelName == "opus" {
		signature = "sigsig"
	}
	turn.Items = append(turn.Items, thinking("discarded reasoningkept reasoning", signature), assistant("ok"), user("slow continuation"))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Serve(ctx, callerA, nil, turn, func(*apppb.BridgeEvent) error { return nil }) }()
	select {
	case <-asked:
	case <-time.After(20 * time.Second):
		cancel()
		close(release)
		t.Fatal("continuation was not requested")
	}
	cancel()
	if err := <-done; err == nil {
		t.Fatal("cancelled continuation succeeded")
	}
	close(release)
	live := modelReads(t, model, "RETRY_HISTORY")
	if len(live) != 3 {
		t.Fatalf("%d requests before cancellation", len(live))
	}
	if !strings.Contains(live[2].messages[0], "previous response had no visible output") || strings.Contains(strings.Join(live[2].messages, ""), "discarded reasoning") {
		t.Fatal("fake model did not exercise a native retry")
	}
	nativeServe(t, a, callerA, turn)
	afterCancel := modelReads(t, model, "RETRY_HISTORY")
	assertCachedPrefix(t, live[2], afterCancel[len(afterCancel)-1], len(live[2].messages))
	a.Close()
	a = &Agent{Command: a.Command, Projects: a.Projects, Engine: a.Engine}
	t.Cleanup(a.Close)
	setNativeAccount(a, "synthetic@example.invalid")
	turn.Items = append(turn.Items, thinking("kept reasoning", "sig"), assistant("ok"), user("after restart"))
	nativeServe(t, a, callerA, turn)
	afterRestart := modelReads(t, model, "RETRY_HISTORY")
	// The borrower's native transcript still preserves the model prefix.
	assertCachedPrefix(t, live[2], afterRestart[len(afterRestart)-1], len(live[2].messages))
	// Neither another caller nor edited input inherits the first run's nudge.
	serveAs(t, a, callerB, turn)
	other := modelReads(t, model, "RETRY_HISTORY")
	if strings.Contains(strings.Join(other[len(other)-1].messages, ""), "previous response had no visible output") {
		t.Fatal("retry metadata crossed callers")
	}
	turn.Items[0] = user("RETRY_HISTORY edited")
	nativeServe(t, a, callerA, turn)
	edited := modelReads(t, model, "RETRY_HISTORY")
	if strings.Contains(strings.Join(edited[len(edited)-1].messages, ""), "previous response had no visible output") {
		t.Fatal("retry metadata applied to edited input")
	}
	// Asking the original input again replaces its answer. This answer has
	// no native retry, so a subsequent cold run must not inherit the old one.
	turn.Items = turn.Items[:1]
	turn.Items[0] = user("RETRY_HISTORY")
	nativeServe(t, a, callerA, turn)
	a.Close()
	a = &Agent{Command: a.Command, Projects: a.Projects, Engine: a.Engine}
	t.Cleanup(a.Close)
	setNativeAccount(a, "synthetic@example.invalid")
	turn.Items = append(turn.Items, thinking("discarded reasoningkept reasoning", "sig"), assistant("ok"), user("continue again"))
	nativeServe(t, a, callerA, turn)
	replaced := modelReads(t, model, "RETRY_HISTORY")
	if strings.Contains(strings.Join(replaced[len(replaced)-1].messages, ""), "previous response had no visible output") {
		t.Fatal("a replaced answer inherited a stale retry")
	}
}
