package app

import (
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"testing"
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
