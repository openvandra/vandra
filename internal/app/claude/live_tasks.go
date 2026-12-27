package claude

import "encoding/json"

// Whether a session has background tasks is read off its transcript, by
// the words Claude Code tells the model they began and ended with, and
// asked of Claude Code itself, which lists those it runs as they change.
// A process is known done with its work only when neither says it has
// any: the words change between releases, and a list is only sent by
// newer ones, only of changes, and not while the Node is away.

// liveTasks says whether line, a background_tasks_changed frame, lists
// any task that is work of the session's: Claude Code marks as ambient
// what it runs for itself. ok is false for a list in another shape.
func liveTasks(line []byte) (some, ok bool) {
	var m struct {
		Tasks *[]struct {
			Ambient bool `json:"ambient"`
		} `json:"tasks"`
	}
	if json.Unmarshal(line, &m) != nil || m.Tasks == nil {
		return false, false
	}
	for _, t := range *m.Tasks {
		if !t.Ambient {
			return true, true
		}
	}
	return false, true
}

// setTasks takes what Claude Code last listed, and leaves it with the
// holder for the next Node. What a holder replays is taken as well: it
// is in order and each list is whole, so the last is how things stand.
func (p *process) setTasks(some bool) {
	p.mu.Lock()
	changed := p.tasks != some
	p.taskGrace = p.taskGrace || p.tasks && !some
	p.tasks = some
	p.mu.Unlock()
	if changed {
		p.keep()
	}
}

// hasTasks says whether Claude Code last listed tasks at work; false
// where it never did, as an older release.
func (p *process) hasTasks() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.tasks
}
