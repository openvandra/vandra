package app

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

func callItem(id string, kind apppb.ToolKind) *apppb.Item {
	return &apppb.Item{Kind: &apppb.Item_ToolCall{ToolCall: &apppb.ToolCall{CallId: id, Title: "t-" + id, Kind: kind}}}
}

func resultItem(call, task string, at int64) *apppb.Item {
	return &apppb.Item{AtMs: at, Kind: &apppb.Item_ToolResult{ToolResult: &apppb.ToolResult{CallId: call, Task: task}}}
}

func endItem(task string, status apppb.TaskStatus) *apppb.Item {
	return &apppb.Item{Kind: &apppb.Item_Task{Task: &apppb.TaskUpdate{Task: task, Status: status}}}
}

func runningIDs(t *taskTracker) []string {
	var out []string
	for _, r := range t.Running {
		out = append(out, r.Task)
	}
	return out
}

// A task runs from the result that started it to news of its end, and a
// copy of that result written again after, as compaction does, does not
// start it again; an update while it runs does not end it.
func TestTrackerFollowsTasksToTheirEnd(t *testing.T) {
	var tr taskTracker
	for _, it := range []*apppb.Item{
		callItem("c1", apppb.ToolKind_TOOL_KIND_DELEGATE),
		resultItem("c1", "a1", 10),
		callItem("c2", apppb.ToolKind_TOOL_KIND_EXECUTE),
		resultItem("c2", "b2", 20),
		endItem("b2", apppb.TaskStatus_TASK_STATUS_UNSPECIFIED),
	} {
		tr.feed(it)
	}
	if got := runningIDs(&tr); len(got) != 2 {
		t.Fatalf("running %v, want a1 and b2", got)
	}
	if r := tr.Running[0]; r.Call != "c1" || r.Title != "t-c1" || r.Kind != int32(apppb.ToolKind_TOOL_KIND_DELEGATE) || r.Since != 10 {
		t.Fatalf("a1 is %+v", r)
	}
	tr.feed(endItem("a1", apppb.TaskStatus_TASK_STATUS_COMPLETED))
	tr.feed(endItem("b2", apppb.TaskStatus_TASK_STATUS_STOPPED))
	tr.feed(resultItem("c1", "a1", 10))
	if got := runningIDs(&tr); len(got) != 0 {
		t.Fatalf("running %v after both ended and a copy of a1's start", got)
	}

	var again taskTracker
	tr.feed(resultItem("c3", "a3", 30))
	if err := again.resume(tr.state()); err != nil {
		t.Fatal(err)
	}
	again.feed(resultItem("c1", "a1", 10))
	if got := runningIDs(&again); len(got) != 1 || got[0] != "a3" {
		t.Fatalf("resumed running %v, want a3 alone", got)
	}
}

// A failed call starts nothing, and the running are bounded.
func TestTrackerBounds(t *testing.T) {
	var tr taskTracker
	failed := resultItem("c0", "x", 1)
	failed.GetToolResult().Error = true
	tr.feed(failed)
	for i := range maxBackground + 5 {
		tr.feed(resultItem("c", string(rune('A'+i)), int64(i)))
	}
	if len(tr.Running) != maxBackground || tr.Running[0].Task != string(rune('A'+5)) {
		t.Fatalf("running %d from %q", len(tr.Running), tr.Running[0].Task)
	}
}

// Tasks end with the process that ran them: none while no process runs
// the session, and only those a process started since it started.
func TestStillRunningEndsWithItsProcess(t *testing.T) {
	start := time.UnixMilli(100_000)
	tasks := []*apppb.BackgroundTask{{Task: "old", SinceMs: 50_000}, {Task: "new", SinceMs: 100_500}}
	s := &apppb.Session{Agent: "claude", Native: "n1"}
	if got := stillRunning(tasks, map[string]map[string]time.Time{"claude": {}}, s); len(got) != 0 {
		t.Fatalf("with no process: %v", got)
	}
	got := stillRunning(tasks, map[string]map[string]time.Time{"claude": {"n1": start}}, s)
	if len(got) != 1 || got[0].GetTask() != "new" {
		t.Fatalf("with a process since %v: %v", start, got)
	}
	if got := stillRunning(tasks, map[string]map[string]time.Time{}, s); len(got) != 2 {
		t.Fatalf("for an agent that cannot say: %v", got)
	}
}

// News of a task that does not name its call is named by the Node, from
// the result that started it, as it ends and after.
func TestTrackerNamesTheCallOfNews(t *testing.T) {
	var tr taskTracker
	tr.feed(resultItem("c1", "a1", 10))
	watch := endItem("a1", apppb.TaskStatus_TASK_STATUS_UNSPECIFIED)
	tr.name(watch)
	end := endItem("a1", apppb.TaskStatus_TASK_STATUS_STOPPED)
	tr.feed(end)
	later := endItem("a1", apppb.TaskStatus_TASK_STATUS_STOPPED)
	tr.name(later)
	other := endItem("zz", apppb.TaskStatus_TASK_STATUS_COMPLETED)
	tr.name(other)
	if watch.GetTask().GetCall() != "c1" || later.GetTask().GetCall() != "c1" || other.GetTask().GetCall() != "" {
		t.Fatalf("named %q, %q and %q", watch.GetTask().GetCall(), later.GetTask().GetCall(), other.GetTask().GetCall())
	}
}

// Before the Node has read a session's transcript it does not know
// whether the session's tasks still run, rather than saying none do, and
// has it read; once read, none is known.
func TestTasksAreNotKnownUntilTheTranscriptIsRead(t *testing.T) {
	agent := listAgent{dir: t.TempDir()}
	if err := os.WriteFile(agent.Transcript(SessionRef{ID: sid}).Path, []byte("a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := &App{transcripts: newTranscripts(sessionsOf(agent), embedded, newFollower()), taskReads: make(chan string, 1), backgroundPoke: make(chan struct{}, 1)}
	if tasked, known := a.taskState(sid); tasked || known {
		t.Fatalf("unread: tasked %t, known %t", tasked, known)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go a.taskReadLoop(ctx)
	deadline := time.Now().Add(5 * time.Second)
	for {
		tasked, known := a.taskState(sid)
		if known {
			if tasked {
				t.Fatal("tasked with no tasks")
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("never read")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
