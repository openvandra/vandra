package claude

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/openvandra/vandra/internal/app"
)

type liveCommands struct {
	session string
	runs    map[string]string
}

// SDKBackgroundTasksChangedMessage replaces the complete set. Older CLIs
// without run ids cannot distinguish a stale request from a resumed task.
func decodeLiveCommands(line []byte) liveCommands {
	var m struct {
		Session string `json:"session_id"`
		Tasks   []struct {
			Task string `json:"task_id"`
			Run  string `json:"run_id"`
			Kind string `json:"task_type"`
		} `json:"tasks"`
	}
	if len(line) > 256<<10 || json.Unmarshal(line, &m) != nil || !sessionID.MatchString(m.Session) || len(m.Tasks) > 256 {
		return liveCommands{}
	}
	live := liveCommands{session: m.Session, runs: make(map[string]string)}
	for _, task := range m.Tasks {
		if _, duplicate := live.runs[task.Task]; duplicate {
			return liveCommands{}
		}
		live.runs[task.Task] = ""
		if task.Kind == "local_bash" && commandTask.MatchString(task.Task) && len(task.Run) <= 256 {
			live.runs[task.Task] = task.Run
		}
	}
	return live
}

func (p *process) setLiveCommands(live liveCommands) {
	p.mu.Lock()
	p.commandsLive = live
	p.mu.Unlock()
}

func (a *Agent) commandRun(s app.SessionRef, task string) (*process, string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	cur := a.procs[s.ID]
	if cur == nil || cur.ending != nil || cur.proc == nil || !cur.proc.alive() {
		return nil, ""
	}
	p := cur.proc
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.commandsLive.session != native(s) || p.native != "" && p.native != p.commandsLive.session {
		return nil, ""
	}
	return p, p.commandsLive.runs[task]
}

func (a *Agent) StopCommand(ctx context.Context, s app.SessionRef, task, run string) error {
	p, current := a.commandRun(s, task)
	if run == "" || run != current {
		return errors.New("claude: background command is no longer available")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err := p.checkedControl(ctx, controlTimeout, map[string]any{"subtype": "stop_task", "task_id": task}, func() error {
		if p.commandsLive.session != native(s) || p.commandsLive.runs[task] != run || p.native != "" && p.native != p.commandsLive.session {
			return errors.New("claude: background command is no longer available")
		}
		return ctx.Err()
	})
	return err
}
