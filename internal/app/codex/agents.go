package codex

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"slices"
	"strings"
	"unicode"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// Codex's subagents each run in a thread of their own, which a call of the
// thread that started it names. The call that spawns one is shown as a
// hand-off, opened onto the subagent's own rollout; the calls that wait
// for, steer or close them as calls of their own.

const (
	spawnTool = "spawn_agent"
	// maxSubagentRead bounds how much of a subagent's rollout is read: its
	// end, where its latest items are.
	maxSubagentRead = 8 << 20
	// maxChildren bounds the remembered subagents of calls.
	maxChildren = 1024
)

// collab is a call about subagents, as either source gives it.
type collab struct {
	id, tool, status, prompt string
	receivers                []string
	// states are the receivers' states, by thread, once the call knows them.
	states map[string]agentState
}

type agentState struct{ status, message string }

// collabTools names the calls as the model makes them; app-server and
// the rollout name some differently.
var collabTools = map[string]string{
	"spawn": spawnTool, "wait": "wait_agent", "send_input": "send_input",
	"resume": "resume_agent", "close": "close_agent", "interrupt": "interrupt_agent",
}

// collabTool names tool, from app-server's "spawnAgent" or the rollout's
// "spawn_agent", as the model calls it.
func collabTool(tool string) string {
	snake := snakeCase(tool)
	if name, ok := collabTools[strings.TrimSuffix(snake, "_agent")]; ok {
		return name
	}
	return snake
}

// snakeCase turns app-server's "pendingInit" into the rollout's
// "pending_init".
func snakeCase(s string) string {
	var b strings.Builder
	for i, r := range s {
		if unicode.IsUpper(r) {
			if i > 0 {
				b.WriteByte('_')
			}
			r = unicode.ToLower(r)
		}
		b.WriteRune(r)
	}
	return b.String()
}

func collabItems(c collab) []*apppb.Item {
	call := &apppb.ToolCall{CallId: c.id, Tool: collabTool(c.tool)}
	if c.prompt != "" {
		line, _, _ := strings.Cut(strings.TrimSpace(c.prompt), "\n")
		call.Title = truncate(line, maxTitle)
		setInput(call, map[string]string{"prompt": c.prompt})
	}
	output := ""
	if call.Tool == spawnTool {
		// What it did is shown from its own rollout.
		call.Kind = apppb.ToolKind_TOOL_KIND_DELEGATE
	} else {
		var lines []string
		for _, id := range c.receivers {
			if s, ok := c.states[id]; ok {
				lines = append(lines, strings.TrimSpace(s.status+": "+s.message))
			}
		}
		output = strings.Join(lines, "\n")
	}
	items := toolItems(call, done(c.status), c.status == "failed", output)
	if len(items) < 2 {
		return items
	}
	if call.Tool == spawnTool && c.status != "failed" && len(c.receivers) > 0 {
		// The subagent runs on past the call that spawned it, as its thread.
		items[1].GetToolResult().Task = c.receivers[0]
	}
	// A call that saw a subagent end, as wait does, ends its task.
	for _, id := range c.receivers {
		if st, ok := c.states[id]; ok {
			if status, ended := agentEnded(st.status); ended {
				items = append(items, taskEnd(c.id+"/ended/"+id, id, status))
			}
		}
	}
	return items
}

// agentEnded says whether a subagent in state status has ended, and how;
// the sources spell states in different cases.
func agentEnded(status string) (apppb.TaskStatus, bool) {
	switch snakeCase(status) {
	case "completed":
		return apppb.TaskStatus_TASK_STATUS_COMPLETED, true
	case "errored":
		return apppb.TaskStatus_TASK_STATUS_FAILED, true
	case "interrupted", "shutdown", "not_found":
		return apppb.TaskStatus_TASK_STATUS_STOPPED, true
	}
	return apppb.TaskStatus_TASK_STATUS_UNSPECIFIED, false
}

// taskEnd is item id, news that the subagent of thread ended.
func taskEnd(id, thread string, status apppb.TaskStatus) *apppb.Item {
	return &apppb.Item{Id: id, Kind: &apppb.Item_Task{Task: &apppb.TaskUpdate{Task: thread, Status: status}}}
}

// activity is a subagent's activity, as Codex's newer multi-agent tools
// record it in place of calls about subagents: its start, under the id of
// the call that spawned it, then news of it.
type activity struct{ id, kind, thread, path string }

func activityItems(a activity) []*apppb.Item {
	if a.thread == "" {
		return nil
	}
	switch snakeCase(a.kind) {
	case "started":
		// The subagent is named by its path, "/root/<task name>".
		name := strings.ReplaceAll(a.path[strings.LastIndex(a.path, "/")+1:], "_", " ")
		call := &apppb.ToolCall{CallId: a.id, Tool: spawnTool, Kind: apppb.ToolKind_TOOL_KIND_DELEGATE, Title: truncate(name, maxTitle)}
		items := toolItems(call, true, false, "")
		items[1].GetToolResult().Task = a.thread
		return items
	case "completed":
		return []*apppb.Item{taskEnd(a.id, a.thread, apppb.TaskStatus_TASK_STATUS_COMPLETED)}
	case "interrupted":
		return []*apppb.Item{taskEnd(a.id, a.thread, apppb.TaskStatus_TASK_STATUS_STOPPED)}
	}
	return nil
}

// liveStates reads app-server's agents' states.
func liveStates(raw map[string]struct {
	Status  string  `json:"status"`
	Message *string `json:"message"`
}) map[string]agentState {
	out := map[string]agentState{}
	for id, s := range raw {
		st := agentState{status: snakeCase(s.Status)}
		if s.Message != nil {
			st.message = *s.Message
		}
		out[id] = st
	}
	return out
}

// rolloutStates reads the rollout's agents' states: a bare state, or one
// with its message, such as {"completed": "…"}.
func rolloutStates(raw map[string]json.RawMessage) map[string]agentState {
	out := map[string]agentState{}
	for id, r := range raw {
		var bare string
		if json.Unmarshal(r, &bare) == nil {
			out[id] = agentState{status: bare}
			continue
		}
		var with map[string]*string
		if json.Unmarshal(r, &with) != nil || len(with) != 1 {
			continue
		}
		for status, msg := range with {
			st := agentState{status: status}
			if msg != nil {
				st.message = *msg
			}
			out[id] = st
		}
	}
	return out
}

// noteChild remembers the subagent a spawning call started.
func (a *Agent) noteChild(call, thread string) {
	if call == "" || !validThread(thread) {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.children == nil || len(a.children) >= maxChildren {
		a.children = map[string]string{}
	}
	a.children[call] = thread
}

// Subagent projects the rollout of the subagent that s's call spawned.
func (a *Agent) Subagent(ctx context.Context, s app.SessionRef, call string) ([]*apppb.Item, bool, error) {
	a.mu.Lock()
	thread := a.children[call]
	a.mu.Unlock()
	if thread == "" {
		thread = a.findChild(ctx, s, call)
	}
	if thread == "" {
		return nil, false, ctx.Err()
	}
	path := a.TranscriptPath(app.SessionRef{Native: thread})
	f, err := os.Open(path)
	if err != nil {
		return nil, false, nil
	}
	defer func() { _ = f.Close() }()
	r := bufio.NewReaderSize(f, 64<<10)
	if info, err := f.Stat(); err == nil && info.Size() > maxSubagentRead {
		if _, err := f.Seek(info.Size()-maxSubagentRead, io.SeekStart); err != nil {
			return nil, false, err
		}
		r.Reset(f)
		// The first line read from the middle is a part of one.
		if _, err := readLine(r); err != nil {
			return nil, true, nil
		}
	}
	var items []*apppb.Item
	for ctx.Err() == nil {
		line, err := readLine(r)
		if len(line) > 0 {
			if got, perr := a.Project(line); perr == nil {
				items = append(items, got...)
			}
		}
		if err != nil {
			break
		}
	}
	return items, true, ctx.Err()
}

// findChild reads, in s's rollout, which subagent call spawned.
func (a *Agent) findChild(ctx context.Context, s app.SessionRef, call string) string {
	tr := a.Transcript(s)
	parts := append(slices.Clone(tr.Copied), app.Part{Path: tr.Path, Size: -1})
	key := []byte(`"id":"` + call + `"`)
	for _, p := range parts {
		f, err := os.Open(p.Path)
		if err != nil {
			continue
		}
		var src io.Reader = f
		if p.Size >= 0 {
			src = io.LimitReader(f, p.Size)
		}
		r := bufio.NewReaderSize(src, 64<<10)
		for ctx.Err() == nil {
			line, err := readLine(r)
			if bytes.Contains(line, key) && (bytes.Contains(line, []byte(`"CollabAgentToolCall"`)) || bytes.Contains(line, []byte(`"SubAgentActivity"`))) {
				// Projecting it remembers its subagent.
				_, _ = a.Project(line)
			}
			if err != nil {
				break
			}
		}
		_ = f.Close()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.children[call]
}

// readLine reads a whole line, however long, without its end.
func readLine(r *bufio.Reader) ([]byte, error) {
	var out []byte
	for {
		part, err := r.ReadSlice('\n')
		out = append(out, part...)
		if err != bufio.ErrBufferFull {
			return bytes.TrimSuffix(out, []byte("\n")), err
		}
	}
}
