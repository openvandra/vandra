//go:build bridgereal

package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/fakemodel"
	"github.com/openvandra/vandra/internal/apppb"
)

// A request whose last answer never reached the requester comes again,
// as it was or followed by another (as /compact's), the answer missing:
// the thread's own session goes on from before that answer, its model
// reading what it read then, rather than being rebuilt from history.
func TestRealEngineTakesARunBackToBeforeAnAnswerNotKept(t *testing.T) {
	for _, after := range []string{"", "Summarize the conversation so far."} {
		name := "resend"
		if after != "" {
			name = "compact"
		}
		t.Run(name, func(t *testing.T) {
			model := fakemodel.NewAnthropic(t, func(fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
				return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Thinking("think"), fakemodel.Text("ok")}}
			})
			a := nativeRealEngine(t, model.URL())
			turn := &apppb.BridgeTurn{Conversation: "taken-back", System: "BRIDGE_SYSTEM", Model: "claude-fake", Items: []*apppb.BridgeItem{user("TAKEN_BACK first")}}
			nativeServe(t, a, callerA, turn)
			session := func() string {
				var b nativeBinding
				if turn.Native == nil || json.Unmarshal(turn.Native.Binding, &b) != nil {
					t.Fatal("no checkpoint")
				}
				return b.ID
			}
			first := session()
			turn.Items = append(turn.Items, thinking("think", "sig"), assistant("ok"), user("second"))
			// Answered, but not kept: the requester holds the checkpoint
			// before it and asks the same again.
			kept := turn.Native
			serveAs(t, a, callerA, turn)
			asked := modelReads(t, model, "TAKEN_BACK")
			before := asked[len(asked)-1]
			turn.Native = kept
			if after != "" {
				turn.Items = append(turn.Items, user(after))
			}
			if got := nativeServe(t, a, callerA, turn); got.text != "ok" {
				t.Fatalf("answer: %+v", got)
			}
			if session() != first {
				t.Fatal("the request was answered by a session rebuilt from history")
			}
			reads := modelReads(t, model, "TAKEN_BACK")
			again := reads[len(reads)-1]
			// What the request added was its last message; the compaction
			// prompt joins it.
			assertCachedPrefix(t, before, again, len(before.messages)-1)
			if after == "" && len(again.messages) != len(before.messages) {
				t.Fatalf("the resend read %d messages, the request %d", len(again.messages), len(before.messages))
			}
		})
	}
}

// A forked side query (such as an auto-mode classifier check or /btw) arriving
// while the main run is parked waiting on a tool call or actively answering
// must fork non-destructively in the same working folder: the side query gets
// the warm cached prefix AND the live main run stays intact for its tool
// result instead of being killed and rebuilt from history.
func TestRealEngineSideForkPreservesLiveToolWaitAndCache(t *testing.T) {
	busyStarted, busyRelease := make(chan struct{}), make(chan struct{})
	model := fakemodel.NewAnthropic(t, func(r fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
		last := r.LastUserText()
		if strings.Contains(last, "busy main turn") {
			close(busyStarted)
			<-busyRelease
			return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("main done")}}
		}
		if strings.Contains(last, "side check") {
			return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("approve")}}
		}
		if len(r.ToolResults()) == 0 && strings.Contains(last, "run the tool") {
			return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{
				fakemodel.Thinking("plan"),
				fakemodel.Text("calling"),
				fakemodel.ToolUse("toolu_01", "echo", map[string]any{"say": "hi"}),
			}}
		}
		return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Thinking("thought"), fakemodel.Text("ok")}}
	})
	a := nativeRealEngine(t, model.URL())
	turn := &apppb.BridgeTurn{
		Conversation: "side-fork",
		System:       "BRIDGE_SYSTEM",
		Model:        "claude-fake",
		Tools:        echoTool,
		Items:        []*apppb.BridgeItem{user("SIDE_FORK first\n" + strings.Repeat("synthetic history content. ", 400))},
	}
	nativeServe(t, a, callerA, turn)
	session := func() string {
		var b nativeBinding
		if turn.Native == nil || json.Unmarshal(turn.Native.Binding, &b) != nil {
			t.Fatal("no checkpoint")
		}
		return b.ID
	}
	first := session()

	// Turn 2 parks the live run waiting on toolu_01.
	prefixBeforeTool := append([]*apppb.BridgeItem{}, turn.Items...)
	prefixBeforeTool = append(prefixBeforeTool, thinking("thought", "sig"), assistant("ok"))
	turn.Items = append(append([]*apppb.BridgeItem{}, prefixBeforeTool...), user("run the tool"))
	called := nativeServe(t, a, callerA, turn)
	if len(called.calls) != 1 {
		t.Fatalf("expected 1 tool call, got %v", called.calls)
	}
	readsBeforeFork := modelReads(t, model, "SIDE_FORK")
	beforeFork := readsBeforeFork[len(readsBeforeFork)-1]

	// Side query (e.g. auto-mode classifier) forks from before the tool call
	// while the live run is parked waiting on toolu_01.
	sideTurn := &apppb.BridgeTurn{
		Conversation: "side-fork",
		System:       "BRIDGE_SYSTEM",
		Model:        "claude-fake",
		Tools:        echoTool,
		Items:        append(append([]*apppb.BridgeItem{}, prefixBeforeTool...), user("side check: safe?")),
	}
	if got := serveAs(t, a, callerA, sideTurn); got.text != "approve" {
		t.Fatalf("side fork answer: %+v", got)
	}
	readsAfterSide := modelReads(t, model, "SIDE_FORK")
	sideRead := readsAfterSide[len(readsAfterSide)-1]
	assertCachedPrefix(t, beforeFork, sideRead, len(beforeFork.messages)-1)

	// Main run must still be alive on its original kept session for the tool result.
	turn.Items = append(turn.Items, thinking("plan", "sig"), assistant("calling"), call(called.calls[0]), result(called.calls[0].Id, "echoed"))
	if got := nativeServe(t, a, callerA, turn); got.text != "ok" {
		t.Fatalf("main tool continuation: %+v", got)
	}
	if session() != first {
		t.Fatalf("live tool-waiting run was killed by side fork (session changed from %s to %s)", first, session())
	}
	readsAfterTool := modelReads(t, model, "SIDE_FORK")
	afterTool := readsAfterTool[len(readsAfterTool)-1]
	assertCachedPrefix(t, beforeFork, afterTool, len(beforeFork.messages))

	// Now start a busy main turn and send a concurrent side fork while it is answering.
	prefixBeforeBusy := append(append([]*apppb.BridgeItem{}, turn.Items...), thinking("thought", "sig"), assistant("ok"))
	busyTurn := &apppb.BridgeTurn{
		Conversation: "side-fork",
		System:       "BRIDGE_SYSTEM",
		Model:        "claude-fake",
		Tools:        echoTool,
		Native:       turn.Native,
		Items:        append(append([]*apppb.BridgeItem{}, prefixBeforeBusy...), user("busy main turn")),
	}
	busyDone := make(chan error, 1)
	go func() {
		busyDone <- a.Serve(context.Background(), callerA, nil, busyTurn, func(*apppb.BridgeEvent) error { return nil })
	}()
	select {
	case <-busyStarted:
	case <-time.After(5 * time.Second):
		close(busyRelease)
		t.Fatal("busy turn did not reach model")
	}

	concurrentSide := &apppb.BridgeTurn{
		Conversation: "side-fork",
		System:       "BRIDGE_SYSTEM",
		Model:        "claude-fake",
		Tools:        echoTool,
		Items:        append(append([]*apppb.BridgeItem{}, prefixBeforeBusy...), user("side check while busy")),
	}
	if got := serveAs(t, a, callerA, concurrentSide); got.text != "approve" {
		close(busyRelease)
		t.Fatalf("concurrent side fork answer: %+v", got)
	}
	close(busyRelease)
	if err := <-busyDone; err != nil {
		t.Fatalf("busy turn failed: %v", err)
	}
	readsAfterBusy := modelReads(t, model, "SIDE_FORK")
	concurrentSideRead := readsAfterBusy[len(readsAfterBusy)-1]
	// Both busyTurn and concurrentSide share the full prefix through afterTool.
	assertCachedPrefix(t, afterTool, concurrentSideRead, len(afterTool.messages))
	for _, read := range []modelRead{sideRead, concurrentSideRead} {
		if strings.Contains(strings.Join(read.messages, ""), a.Engine) {
			t.Error("side fork exposed the private working folder")
		}
	}

	a.Close()
	assertNoNativeFiles(t, a)
}

// A resend after a dropped tool_use response must take back the dead pending
// run instead of forking onto a kept==nil side run and orphaning the pending
// kept run for keptTTL.
func TestRealEngineResendAfterLostToolUseTakesBackPendingRun(t *testing.T) {
	var toolCalls atomic.Int32
	model := fakemodel.NewAnthropic(t, func(r fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
		if len(r.ToolResults()) == 0 && strings.Contains(r.LastUserText(), "run the tool") {
			n := toolCalls.Add(1)
			return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{
				fakemodel.Thinking("plan"),
				fakemodel.Text("calling"),
				fakemodel.ToolUse(fmt.Sprintf("toolu_resend_%d", n), "echo", map[string]any{"say": "hi"}),
			}}
		}
		return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Thinking("thought"), fakemodel.Text("ok")}}
	})
	a := nativeRealEngine(t, model.URL())
	turn := &apppb.BridgeTurn{
		Conversation: "resend-tool-use",
		System:       "BRIDGE_SYSTEM",
		Model:        "claude-fake",
		Tools:        echoTool,
		Items:        []*apppb.BridgeItem{user("RESEND_TOOL_USE first")},
	}
	nativeServe(t, a, callerA, turn)
	session := func() string {
		var b nativeBinding
		if turn.Native == nil || json.Unmarshal(turn.Native.Binding, &b) != nil {
			t.Fatal("no checkpoint")
		}
		return b.ID
	}
	first := session()
	keptBeforeTool := turn.Native

	// Turn 2 produces tool_use, but the requester loses the answer and keeps
	// only the Turn 1 checkpoint.
	turn.Items = append(turn.Items, thinking("thought", "sig"), assistant("ok"), user("run the tool"))
	lost := serveAs(t, a, callerA, turn)
	if len(lost.calls) != 1 {
		t.Fatalf("expected 1 tool call, got %v", lost.calls)
	}
	readsBeforeResend := modelReads(t, model, "RESEND_TOOL_USE")
	beforeResend := readsBeforeResend[len(readsBeforeResend)-1]

	// Requester resends the exact same Turn 2 with the Turn 1 checkpoint.
	turn.Native = keptBeforeTool
	retried := nativeServe(t, a, callerA, turn)
	if len(retried.calls) != 1 {
		t.Fatalf("resent turn did not produce tool call: %+v", retried)
	}
	if session() != first {
		t.Fatalf("resend forked or rebuilt instead of taking back pending run: got %s, want %s", session(), first)
	}
	a.mu.Lock()
	keptCount := len(a.kept)
	a.mu.Unlock()
	if keptCount != 1 {
		t.Fatalf("orphaned kept runs after resend: len(a.kept) = %d, want 1", keptCount)
	}
	readsAfterResend := modelReads(t, model, "RESEND_TOOL_USE")
	afterResend := readsAfterResend[len(readsAfterResend)-1]
	assertCachedPrefix(t, beforeResend, afterResend, len(beforeResend.messages)-1)

	// Continuing with the retried tool call's result stays on the same kept run.
	turn.Items = append(turn.Items, thinking("plan", "sig"), assistant("calling"), call(retried.calls[0]), result(retried.calls[0].Id, "echoed"))
	if got := nativeServe(t, a, callerA, turn); got.text != "ok" {
		t.Fatalf("continuation after resend: %+v", got)
	}
	if session() != first {
		t.Fatalf("continuation lost kept session: got %s, want %s", session(), first)
	}
	a.Close()
	assertNoNativeFiles(t, a)
}
