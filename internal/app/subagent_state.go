package app

import (
	"context"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// subagentEnds asks only about children still shown running, outside the state
// transaction: a plugin may have to read its child's transcript from disk.
func (a *App) subagentEnds(ctx context.Context, subs map[string]*[]*apppb.Subagent) map[string]map[string]apppb.SubagentState {
	out := map[string]map[string]apppb.SubagentState{}
	for id, p := range subs {
		if !anyRunning(*p) {
			continue
		}
		ref, agent, ok, err := a.lookup(ctx, id)
		if err != nil || !ok {
			continue
		}
		tracker, ok := as[SubagentTracking](agent)
		if !ok {
			continue
		}
		children := *p
		for _, child := range children {
			if child.GetState() != apppb.SubagentState_SUBAGENT_STATE_RUNNING {
				continue
			}
			state, err := tracker.SubagentState(ctx, ref, child.GetCall())
			if err != nil || (state != apppb.SubagentState_SUBAGENT_STATE_STOPPED && state != apppb.SubagentState_SUBAGENT_STATE_DONE && state != apppb.SubagentState_SUBAGENT_STATE_FAILED) {
				continue
			}
			if out[id] == nil {
				out[id] = map[string]apppb.SubagentState{}
			}
			out[id][child.GetCall()] = state
		}
	}
	return out
}

// endSubagents feeds the same terminal news as the parent's notifications,
// keeping taskState and the published session in agreement.
func (t *transcripts) endSubagents(ends map[string]map[string]apppb.SubagentState) {
	for id, children := range ends {
		t.mu.Lock()
		x := t.indexes[id]
		t.mu.Unlock()
		if x == nil {
			continue
		}
		func() {
			defer x.lock("subagent ends")()
			for call, state := range children {
				status := apppb.TaskStatus_TASK_STATUS_COMPLETED
				if state == apppb.SubagentState_SUBAGENT_STATE_STOPPED {
					status = apppb.TaskStatus_TASK_STATUS_STOPPED
				}
				if state == apppb.SubagentState_SUBAGENT_STATE_FAILED {
					status = apppb.TaskStatus_TASK_STATUS_FAILED
				}
				task := ""
				for _, running := range x.tasks.Running {
					if running.Call == call {
						task = running.Task
						break
					}
				}
				x.tasks.feed(&apppb.Item{Kind: &apppb.Item_Task{Task: &apppb.TaskUpdate{Call: call, Task: task, Status: status}}})
			}
			x.dirty = true
			x.takeTasks()
			x.save()
		}()
	}
}
