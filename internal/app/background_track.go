package app

import (
	"cmp"
	"encoding/json"
	"slices"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

const (
	// maxBackground bounds the tasks a session shows running; past it the
	// oldest are let go of.
	maxBackground = 32
	// maxCallsSeen bounds the calls remembered to name the task a later
	// result says they started.
	maxCallsSeen = 256
	// maxEnded bounds the tasks remembered to have ended, so that a copy
	// of the result that started one, as an agent's compaction writes,
	// does not start it again.
	maxEnded = 1024
)

// taskTracker follows the background tasks of one transcript as its items
// are indexed, in order: a task runs from the result of the call that
// started it until news of its end.
type taskTracker struct {
	Calls   []seenCall    `json:"calls,omitempty"`
	Running []runningTask `json:"running,omitempty"`
	Ended   []endedTask   `json:"ended,omitempty"`
	// Subagents are the latest subagents calls ran.
	Subagents []trackedSubagent `json:"subagents,omitempty"`
	// changed marks Running or Subagents changed since last taken.
	changed bool
}

// seenCall is a call that may start a background task.
type seenCall struct {
	ID    string `json:"id"`
	Title string `json:"title,omitempty"`
	Kind  int32  `json:"kind"`
}

// endedTask is a task that ended, and the call that started it where known:
// what it was, and how and when it ended.
type endedTask struct {
	Task   string `json:"task"`
	Call   string `json:"call,omitempty"`
	Title  string `json:"title,omitempty"`
	Kind   int32  `json:"kind,omitempty"`
	Since  int64  `json:"since,omitempty"`
	Status int32  `json:"status,omitempty"`
	Exit   *int32 `json:"exit,omitempty"`
	At     int64  `json:"at,omitempty"`
}

type runningTask struct {
	Task  string `json:"task"`
	Call  string `json:"call"`
	Title string `json:"title,omitempty"`
	Kind  int32  `json:"kind"`
	Since int64  `json:"since,omitempty"`
}

func (t *taskTracker) feed(it *apppb.Item) {
	t.feedSubagent(it)
	switch k := it.GetKind().(type) {
	case *apppb.Item_ToolCall:
		c := k.ToolCall
		if c.GetKind() != apppb.ToolKind_TOOL_KIND_DELEGATE && c.GetKind() != apppb.ToolKind_TOOL_KIND_EXECUTE {
			return
		}
		if len(t.Calls) == maxCallsSeen {
			t.Calls = slices.Delete(t.Calls, 0, 1)
		}
		t.Calls = append(t.Calls, seenCall{ID: c.GetCallId(), Title: c.GetTitle(), Kind: int32(c.GetKind())})
	case *apppb.Item_ToolResult:
		r := k.ToolResult
		task := r.GetTask()
		if task == "" || r.GetError() || t.ended(task) >= 0 ||
			slices.ContainsFunc(t.Running, func(x runningTask) bool { return x.Task == task }) {
			return
		}
		run := runningTask{Task: task, Call: r.GetCallId(), Since: it.GetAtMs()}
		if i := slices.IndexFunc(t.Calls, func(c seenCall) bool { return c.ID == r.GetCallId() }); i >= 0 {
			run.Title, run.Kind = t.Calls[i].Title, t.Calls[i].Kind
		}
		if len(t.Running) == maxBackground {
			t.Running = slices.Delete(t.Running, 0, 1)
		}
		t.Running, t.changed = append(t.Running, run), true
	case *apppb.Item_Task:
		u := k.Task
		if u.GetStatus() == apppb.TaskStatus_TASK_STATUS_UNSPECIFIED || u.GetTask() == "" {
			return
		}
		if t.ended(u.GetTask()) < 0 {
			if len(t.Ended) == maxEnded {
				t.Ended = slices.Delete(t.Ended, 0, 1)
			}
			e := endedTask{Task: u.GetTask(), Call: cmp.Or(u.GetCall(), t.callOf(u.GetTask())),
				Status: int32(u.GetStatus()), At: it.GetAtMs()}
			if u.ExitCode != nil {
				e.Exit = new(u.GetExitCode())
			}
			if i := slices.IndexFunc(t.Running, func(r runningTask) bool { return r.Task == u.GetTask() }); i >= 0 {
				e.Title, e.Kind, e.Since = t.Running[i].Title, t.Running[i].Kind, t.Running[i].Since
			}
			t.Ended = append(t.Ended, e)
		}
		n := len(t.Running)
		t.Running = slices.DeleteFunc(t.Running, func(x runningTask) bool { return x.Task == u.GetTask() })
		t.changed = t.changed || len(t.Running) != n
	}
}

func (t *taskTracker) ended(task string) int {
	return slices.IndexFunc(t.Ended, func(e endedTask) bool { return e.Task == task })
}

// callOf is the call that started task, where the tracker knows it.
func (t *taskTracker) callOf(task string) string {
	if i := slices.IndexFunc(t.Running, func(r runningTask) bool { return r.Task == task }); i >= 0 {
		return t.Running[i].Call
	}
	if i := t.ended(task); i >= 0 {
		return t.Ended[i].Call
	}
	return ""
}

// name sets on news of a task the call that started it, where the news
// does not say and the tracker knows.
func (t *taskTracker) name(it *apppb.Item) {
	if u := it.GetTask(); u != nil && u.GetCall() == "" {
		u.Call = t.callOf(u.GetTask())
	}
}

// state is what the tracker has learned so far, for resume.
func (t *taskTracker) state() []byte {
	b, _ := json.Marshal(t)
	return b
}

// resume takes up a state; an empty one starts afresh.
func (t *taskTracker) resume(state []byte) error {
	*t = taskTracker{changed: true}
	if len(state) == 0 {
		return nil
	}
	return json.Unmarshal(state, t)
}

// running are the tasks still running as far as the transcript says.
func (t *taskTracker) running() []*apppb.BackgroundTask {
	out := make([]*apppb.BackgroundTask, 0, len(t.Running))
	for _, r := range t.Running {
		out = append(out, &apppb.BackgroundTask{
			Task: r.Task, Call: r.Call, Title: r.Title, Kind: apppb.ToolKind(r.Kind), SinceMs: r.Since,
		})
	}
	return out
}

// started is task as it started, and as it ended if it has: ok is false
// for a task the transcript names no start or end of.
func (t *taskTracker) started(task string) (r runningTask, end *endedTask, ok bool) {
	if i := t.ended(task); i >= 0 {
		e := t.Ended[i]
		return runningTask{Task: e.Task, Call: e.Call, Title: e.Title, Kind: e.Kind, Since: e.Since}, &e, true
	}
	if i := slices.IndexFunc(t.Running, func(x runningTask) bool { return x.Task == task }); i >= 0 {
		return t.Running[i], nil, true
	}
	return runningTask{}, nil, false
}
