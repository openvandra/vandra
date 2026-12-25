package app

import (
	"cmp"
	"slices"

	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// maxSubagents bounds the subagents a session shows; past it the oldest
// are let go of.
const maxSubagents = 16

// trackedSubagent is a subagent a call ran, as far as the transcript says.
type trackedSubagent struct {
	Call  string `json:"call"`
	Model string `json:"model,omitempty"`
	Title string `json:"title,omitempty"`
	Since int64  `json:"since,omitempty"`
	State int32  `json:"state"`
}

// feedSubagent follows the subagents in it: one runs from the call that
// starts it until the call's result, or, where the result left it running
// in the background, until news of its task's end.
func (t *taskTracker) feedSubagent(it *apppb.Item) {
	switch k := it.GetKind().(type) {
	case *apppb.Item_ToolCall:
		c := k.ToolCall
		if c.GetKind() != apppb.ToolKind_TOOL_KIND_DELEGATE || c.GetCallId() == "" {
			return
		}
		if i := t.subagent(c.GetCallId()); i >= 0 {
			// A copy, as compaction writes, or the call told again.
			if c.GetTitle() != "" && t.Subagents[i].Title != c.GetTitle() {
				t.Subagents[i].Title, t.changed = c.GetTitle(), true
			}
			return
		}
		if len(t.Subagents) == maxSubagents {
			t.Subagents = slices.Delete(t.Subagents, 0, 1)
		}
		t.Subagents = append(t.Subagents, trackedSubagent{
			Call: c.GetCallId(), Title: c.GetTitle(), Since: it.GetAtMs(),
			State: int32(apppb.SubagentState_SUBAGENT_STATE_RUNNING),
		})
		t.changed = true
	case *apppb.Item_ToolResult:
		r := k.ToolResult
		if r.GetTask() != "" && !r.GetError() {
			// Left running, as its task.
			return
		}
		state := apppb.SubagentState_SUBAGENT_STATE_DONE
		if r.GetError() {
			state = apppb.SubagentState_SUBAGENT_STATE_FAILED
		}
		t.endSubagent(r.GetCallId(), state)
	case *apppb.Item_Task:
		u := k.Task
		state := apppb.SubagentState_SUBAGENT_STATE_DONE
		switch u.GetStatus() {
		case apppb.TaskStatus_TASK_STATUS_UNSPECIFIED:
			return
		case apppb.TaskStatus_TASK_STATUS_FAILED:
			state = apppb.SubagentState_SUBAGENT_STATE_FAILED
		case apppb.TaskStatus_TASK_STATUS_STOPPED:
			state = apppb.SubagentState_SUBAGENT_STATE_STOPPED
		}
		t.endSubagent(cmp.Or(u.GetCall(), t.callOf(u.GetTask())), state)
	case *apppb.Item_Interruption:
		// The turn was stopped, and the subagents its calls ran with it;
		// those left in the background need news of their own end.
		for i := range t.Subagents {
			s := &t.Subagents[i]
			if s.State == int32(apppb.SubagentState_SUBAGENT_STATE_RUNNING) && !t.inBackground(s.Call) {
				s.State, t.changed = int32(apppb.SubagentState_SUBAGENT_STATE_STOPPED), true
			}
		}
	}
}

func (t *taskTracker) subagent(call string) int {
	return slices.IndexFunc(t.Subagents, func(s trackedSubagent) bool { return s.Call == call })
}

func (t *taskTracker) inBackground(call string) bool {
	return slices.ContainsFunc(t.Running, func(r runningTask) bool { return r.Call == call })
}

// endSubagent ends call's subagent, if it runs.
func (t *taskTracker) endSubagent(call string, state apppb.SubagentState) {
	i := t.subagent(call)
	if call == "" || i < 0 || t.Subagents[i].State != int32(apppb.SubagentState_SUBAGENT_STATE_RUNNING) {
		return
	}
	t.Subagents[i].State, t.changed = int32(state), true
}

// subagents are what the tracker knows of them, oldest first.
func (t *taskTracker) subagents() []*apppb.Subagent {
	out := make([]*apppb.Subagent, 0, len(t.Subagents))
	for _, s := range t.Subagents {
		out = append(out, &apppb.Subagent{Call: s.Call, Model: s.Model, Title: s.Title, SinceMs: s.Since, State: apppb.SubagentState(s.State)})
	}
	return out
}

// subagentsNow are subs as they stand for s, whose tasks still running in
// the background are background: one the transcript has running runs on
// only while s's turn runs, or as one of those tasks. Others were stopped
// without the transcript saying so.
func subagentsNow(subs []*apppb.Subagent, background []*apppb.BackgroundTask, s *apppb.Session) []*apppb.Subagent {
	turn := s.GetState() == apppb.SessionState_SESSION_STATE_RUNNING ||
		s.GetState() == apppb.SessionState_SESSION_STATE_CANCELLING || s.GetElsewhere().GetBusy()
	out := make([]*apppb.Subagent, 0, len(subs))
	for _, sub := range subs {
		if sub.GetState() == apppb.SubagentState_SUBAGENT_STATE_RUNNING && !turn &&
			!slices.ContainsFunc(background, func(b *apppb.BackgroundTask) bool { return b.GetCall() == sub.GetCall() }) {
			sub = proto.Clone(sub).(*apppb.Subagent)
			sub.State = apppb.SubagentState_SUBAGENT_STATE_STOPPED
		}
		out = append(out, sub)
	}
	return out
}

// anyRunning says whether one of subs runs.
func anyRunning(subs []*apppb.Subagent) bool {
	return slices.ContainsFunc(subs, func(s *apppb.Subagent) bool {
		return s.GetState() == apppb.SubagentState_SUBAGENT_STATE_RUNNING
	})
}
