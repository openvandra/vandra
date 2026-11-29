package app

import (
	"fmt"
	"testing"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

func subagentStates(subs []*apppb.Subagent) map[string]apppb.SubagentState {
	out := map[string]apppb.SubagentState{}
	for _, s := range subs {
		out[s.GetCall()] = s.GetState()
	}
	return out
}

// A subagent runs until its call returns, or, left in the background,
// until its task's news; a stopped turn stops those of its own calls, and
// a copy of a call or result, as compaction writes, changes nothing.
func TestTrackerFollowsSubagents(t *testing.T) {
	var tr taskTracker
	errored := resultItem("c3", "", 0)
	errored.GetToolResult().Error = true
	for _, it := range []*apppb.Item{
		{AtMs: 5, Kind: callItem("c1", apppb.ToolKind_TOOL_KIND_DELEGATE).Kind},
		callItem("x", apppb.ToolKind_TOOL_KIND_EXECUTE),
		callItem("c2", apppb.ToolKind_TOOL_KIND_DELEGATE),
		callItem("c3", apppb.ToolKind_TOOL_KIND_DELEGATE),
		callItem("c4", apppb.ToolKind_TOOL_KIND_DELEGATE),
		resultItem("c1", "", 10),
		resultItem("c2", "bg2", 10),
		errored,
	} {
		tr.feed(it)
	}
	subs := tr.subagents()
	if len(subs) != 4 || subs[0].GetTitle() != "t-c1" || subs[0].GetSinceMs() != 5 {
		t.Fatalf("subagents %v", subs)
	}
	want := map[string]apppb.SubagentState{
		"c1": apppb.SubagentState_SUBAGENT_STATE_DONE,
		"c2": apppb.SubagentState_SUBAGENT_STATE_RUNNING,
		"c3": apppb.SubagentState_SUBAGENT_STATE_FAILED,
		"c4": apppb.SubagentState_SUBAGENT_STATE_RUNNING,
	}
	if got := subagentStates(subs); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("states %v, want %v", got, want)
	}
	tr.feed(&apppb.Item{Kind: &apppb.Item_Interruption{Interruption: &apppb.Interruption{}}})
	want["c4"] = apppb.SubagentState_SUBAGENT_STATE_STOPPED
	if got := subagentStates(tr.subagents()); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("after interruption %v, want %v", got, want)
	}
	// News of the task names it, not the call.
	tr.feed(endItem("bg2", apppb.TaskStatus_TASK_STATUS_COMPLETED))
	tr.feed(callItem("c2", apppb.ToolKind_TOOL_KIND_DELEGATE))
	tr.feed(resultItem("c2", "bg2", 10))
	want["c2"] = apppb.SubagentState_SUBAGENT_STATE_DONE
	if got := subagentStates(tr.subagents()); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("after news and copies %v, want %v", got, want)
	}

	var again taskTracker
	if err := again.resume(tr.state()); err != nil || len(again.subagents()) != 4 {
		t.Fatalf("resumed %v, %v", again.subagents(), err)
	}
}

func TestTrackerKeepsTheLatestSubagents(t *testing.T) {
	var tr taskTracker
	for i := range maxSubagents + 3 {
		tr.feed(callItem(fmt.Sprint("c", i), apppb.ToolKind_TOOL_KIND_DELEGATE))
	}
	subs := tr.subagents()
	if len(subs) != maxSubagents || subs[0].GetCall() != "c3" {
		t.Fatalf("kept %d from %s", len(subs), subs[0].GetCall())
	}
}

// One the transcript has running stops being shown so once its session's
// turn ends, unless it went on in the background.
func TestSubagentsNowEndWithTheirTurn(t *testing.T) {
	running := apppb.SubagentState_SUBAGENT_STATE_RUNNING
	subs := []*apppb.Subagent{{Call: "fg", State: running}, {Call: "bg", State: running}}
	background := []*apppb.BackgroundTask{{Call: "bg", Task: "t"}}
	busy := &apppb.Session{State: apppb.SessionState_SESSION_STATE_RUNNING}
	if got := subagentStates(subagentsNow(subs, nil, busy)); got["fg"] != running || got["bg"] != running {
		t.Fatalf("while its turn runs: %v", got)
	}
	idle := &apppb.Session{State: apppb.SessionState_SESSION_STATE_IDLE}
	got := subagentStates(subagentsNow(subs, background, idle))
	if got["fg"] != apppb.SubagentState_SUBAGENT_STATE_STOPPED || got["bg"] != running {
		t.Fatalf("after its turn: %v", got)
	}
	if subs[0].GetState() != running {
		t.Fatal("changed what it was given")
	}
	if !anyRunning(subagentsNow(subs, nil, &apppb.Session{Elsewhere: &apppb.Elsewhere{Busy: true}})) {
		t.Fatal("a turn run elsewhere ended its subagents")
	}
}
