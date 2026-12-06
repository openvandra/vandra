package app

import "context"

// readSubagentModels fills unknown models outside the state transaction.
// Known models stay with the tracked call, avoiding repeated transcript reads.
func (a *App) readSubagentModels(ctx context.Context) {
	for id, subs := range a.transcripts.subagents() {
		missing := false
		for _, sub := range *subs {
			missing = missing || sub.GetModel() == ""
		}
		if !missing {
			continue
		}
		ref, agent, ok, err := a.lookup(ctx, id)
		if err != nil || !ok {
			continue
		}
		reader, ok := as[SubagentModeling](agent)
		if !ok {
			continue
		}
		for _, sub := range *subs {
			if sub.GetModel() != "" {
				continue
			}
			model, err := reader.SubagentModel(ctx, ref, sub.GetCall())
			if err == nil && model != "" && len(model) <= 256 {
				a.transcripts.subagentModel(id, sub.GetCall(), model)
			}
		}
	}
}

func (t *transcripts) subagentModel(id, call, model string) {
	t.mu.Lock()
	x := t.indexes[id]
	t.mu.Unlock()
	if x == nil {
		return
	}
	defer x.lock("subagent model")()
	i := x.tasks.subagent(call)
	if i < 0 || x.tasks.Subagents[i].Model == model {
		return
	}
	x.tasks.Subagents[i].Model = model
	x.tasks.changed = true
	x.dirty = true
	x.takeTasks()
	x.save()
}
