package app

import (
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
)

func TestChildTerminalStatesEndBackgroundTasksWithoutParentNotifications(t *testing.T) {
	x := &index{}
	for _, call := range []string{"stopped", "active", "done"} {
		x.tasks.feed(callItem(call, apppb.ToolKind_TOOL_KIND_DELEGATE))
		x.tasks.feed(resultItem(call, "task-"+call, 10))
	}
	x.tasks.feed(&apppb.Item{Kind: &apppb.Item_Interruption{Interruption: &apppb.Interruption{}}})
	tr := &transcripts{indexes: map[string]*index{"s": x}}
	tr.endSubagents(map[string]map[string]apppb.SubagentState{"s": {
		"stopped": apppb.SubagentState_SUBAGENT_STATE_STOPPED,
		"done":    apppb.SubagentState_SUBAGENT_STATE_DONE,
	}})
	states := subagentStates(x.tasks.subagents())
	if states["stopped"] != apppb.SubagentState_SUBAGENT_STATE_STOPPED || states["active"] != apppb.SubagentState_SUBAGENT_STATE_RUNNING || states["done"] != apppb.SubagentState_SUBAGENT_STATE_DONE {
		t.Fatalf("states: %v", states)
	}
	if running := x.tasks.running(); len(running) != 1 || running[0].GetCall() != "active" {
		t.Fatalf("background: %v", running)
	}
	for _, call := range []string{"stopped", "done"} {
		x.tasks.feed(resultItem(call, "task-"+call, 10))
	}
	if len(x.tasks.running()) != 1 {
		t.Fatal("repeated launch results resurrected ended children")
	}
}

func TestRecordedSubagentModelStaysWithItsCall(t *testing.T) {
	x := &index{}
	x.tasks.feed(callItem("child", apppb.ToolKind_TOOL_KIND_DELEGATE))
	tr := &transcripts{indexes: map[string]*index{"s": x}}
	tr.subagentModel("s", "child", "recorded-child")
	tr.subagentModel("s", "missing", "other")
	x.tasks.feed(resultItem("child", "", 10))
	subs := x.tasks.subagents()
	if len(subs) != 1 || subs[0].GetModel() != "recorded-child" || subs[0].GetState() != apppb.SubagentState_SUBAGENT_STATE_DONE {
		t.Fatalf("subagents: %v", subs)
	}
}
