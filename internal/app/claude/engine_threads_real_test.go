//go:build bridgereal

package claude

import (
	"encoding/json"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/fakemodel"
	"github.com/openvandra/vandra/internal/apppb"
)

// A session and its subagents name the same conversation: each thread
// keeps a run of its own as their turns interleave, and, its run closed,
// resumes its own Claude Code session from its own checkpoint.
func TestRealEngineKeepsSubagentThreadsApart(t *testing.T) {
	model := fakemodel.NewAnthropic(t, func(fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
		return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("ok")}}
	})
	a := nativeRealEngine(t, model.URL())
	threads := []*apppb.BridgeTurn{
		{Conversation: "shared", System: "MAIN_SYSTEM", Model: "claude-fake", Items: []*apppb.BridgeItem{user("main task")}},
		{Conversation: "shared", System: "SUBAGENT_SYSTEM", Model: "claude-fake", Items: []*apppb.BridgeItem{user("first subtask")}},
		{Conversation: "shared", System: "SUBAGENT_SYSTEM", Model: "claude-fake", Items: []*apppb.BridgeItem{user("second subtask")}},
	}
	runOf := func(turn *apppb.BridgeTurn) string {
		t.Helper()
		var b nativeBinding
		if turn.Native == nil || json.Unmarshal(turn.Native.Binding, &b) != nil {
			t.Fatal("no checkpoint")
		}
		return b.ID
	}
	ids := map[string]bool{}
	for round := range 2 {
		for i, turn := range threads {
			before := ""
			if round > 0 {
				before = runOf(turn)
				turn.Items = append(turn.Items, assistant("ok"), user("go on"))
			}
			if got := nativeServe(t, a, callerA, turn); got.text != "ok" {
				t.Fatalf("thread %d: %+v", i, got)
			}
			if round > 0 && runOf(turn) != before {
				t.Fatalf("thread %d went on in another run", i)
			}
			ids[runOf(turn)] = true
		}
	}
	if len(ids) != len(threads) {
		t.Fatalf("%d runs for %d threads", len(ids), len(threads))
	}
	a.Close()
	a = &Agent{Command: a.Command, Projects: a.Projects, Engine: a.Engine}
	setNativeAccount(a, "synthetic@example.invalid")
	t.Cleanup(a.Close)
	for i, turn := range threads {
		id := runOf(turn)
		turn.Items = append(turn.Items, assistant("ok"), user("after restart"))
		nativeServe(t, a, callerA, turn)
		if a.kept[id] == nil {
			t.Fatalf("thread %d did not resume its own checkpoint", i)
		}
	}
}
