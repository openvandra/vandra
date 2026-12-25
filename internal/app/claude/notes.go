package claude

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/openvandra/vandra/internal/apppb"
)

// Claude Code records some events as user messages of its own: where the
// user stopped it, the summary it compacted to, the slash commands the user
// ran, and their output. These map to items of their own kinds rather than
// to things the user said.

// interruptions are the texts Claude Code writes where the user stopped it.
var interruptions = map[string]bool{
	"[Request interrupted by user]":              true,
	"[Request interrupted by user for tool use]": true,
}

var (
	commandName = regexp.MustCompile(`(?s)<command-name>(.*?)</command-name>`)
	commandArgs = regexp.MustCompile(`(?s)<command-args>(.*?)</command-args>`)
	// commandOutput matches the whole of a command's recorded output.
	commandOutput = regexp.MustCompile(`(?s)^<local-command-(stdout|stderr)>(.*)</local-command-(?:stdout|stderr)>$`)
)

// userNote maps the text of a user entry that Claude Code wrote itself, or
// returns nil for text the user wrote.
func userNote(id, text string) *apppb.Item {
	if interruptions[text] {
		return &apppb.Item{Id: id, Kind: &apppb.Item_Interruption{Interruption: &apppb.Interruption{}}}
	}
	if m := commandName.FindStringSubmatch(text); m != nil && strings.HasPrefix(text, "<command-name>") {
		typed := strings.TrimSpace(m[1])
		if typed == "/compact" {
			return skipped
		}
		if a := commandArgs.FindStringSubmatch(text); a != nil && strings.TrimSpace(a[1]) != "" {
			typed += " " + strings.TrimSpace(a[1])
		}
		return &apppb.Item{Id: id, Kind: &apppb.Item_User{User: &apppb.UserMessage{Text: typed}}}
	}
	if out, isErr, ok := parseOutput(text); ok {
		if out == "" || compacted(out) {
			return skipped
		}
		return notice(id, out, isErr)
	}
	return nil
}

// taskField matches one field of a task notification, by its tag.
var taskField = regexp.MustCompile(`(?s)<(task-id|tool-use-id|status|summary|event|subagent_tokens|tool_uses|duration_ms)>(.*?)</(?:task-id|tool-use-id|status|summary|event|subagent_tokens|tool_uses|duration_ms)>`)

var taskStatuses = map[string]apppb.TaskStatus{
	"completed": apppb.TaskStatus_TASK_STATUS_COMPLETED,
	"failed":    apppb.TaskStatus_TASK_STATUS_FAILED,
	"killed":    apppb.TaskStatus_TASK_STATUS_STOPPED,
	"stopped":   apppb.TaskStatus_TASK_STATUS_STOPPED,
}

// taskNote maps what Claude Code tells the model of a task it left running
// in the background (a subagent, a command, a watch) to an update of that
// task, or of each it names; nil if it names none.
func taskNote(id, text string) []*apppb.Item {
	u := &apppb.TaskUpdate{}
	// A subagent's result is its own words, which may hold anything: it is
	// taken out whole first, so nothing in it reads as a field.
	if start := strings.Index(text, "<result>"); start >= 0 {
		if end := strings.LastIndex(text, "</result>"); end > start {
			u.Result = truncate(strings.TrimSpace(text[start+len("<result>"):end]), maxOutput)
			text = text[:start] + text[end+len("</result>"):]
		}
	}
	var tasks []string
	for _, m := range taskField.FindAllStringSubmatch(text, -1) {
		v := strings.TrimSpace(m[2])
		switch m[1] {
		case "task-id":
			// News of several tasks at once, as of those a restart of
			// Claude Code left behind, ends with an id of no task.
			if !strings.HasPrefix(v, "__") && !slices.Contains(tasks, v) {
				tasks = append(tasks, v)
			}
		case "tool-use-id":
			u.Call = v
		case "status":
			u.Status = taskStatuses[v]
		case "summary":
			u.Summary = truncate(v, maxOutput)
		case "event":
			u.Event = truncate(v, maxOutput)
		case "subagent_tokens":
			u.Tokens, _ = strconv.ParseInt(v, 10, 64)
		case "tool_uses":
			u.ToolUses, _ = strconv.ParseInt(v, 10, 64)
		case "duration_ms":
			u.DurationMs, _ = strconv.ParseInt(v, 10, 64)
		}
	}
	if len(tasks) == 0 || u.Summary == "" {
		return nil
	}
	if u.Status == apppb.TaskStatus_TASK_STATUS_UNSPECIFIED && watchEnded.MatchString(u.Event) {
		u.Status = apppb.TaskStatus_TASK_STATUS_STOPPED
	}
	u.Task = tasks[0]
	u.ExitCode = exitCode(u.Summary)
	items := []*apppb.Item{{Id: id, Kind: &apppb.Item_Task{Task: u}}}
	// The others end as the first does; its summary, of them all, is
	// said once.
	for _, task := range tasks[1:] {
		items = append(items, &apppb.Item{Id: id + "/task:" + task, Kind: &apppb.Item_Task{Task: &apppb.TaskUpdate{Task: task, Status: u.Status}}})
	}
	return items
}

// exited matches the exit code a background command's summary ends with:
// "completed (exit code 0)", "failed with exit code 1". The command, quoted
// before it, may say anything, so the last is taken.
var exited = regexp.MustCompile(`(?:\(exit code|with exit code) (-?\d+)`)

// exitCode is the exit code summary says a command ended with, if any.
func exitCode(summary string) *int32 {
	if !strings.HasPrefix(summary, "Background command ") {
		return nil
	}
	all := exited.FindAllStringSubmatch(summary, -1)
	if len(all) == 0 {
		return nil
	}
	n, err := strconv.ParseInt(all[len(all)-1][1], 10, 32)
	if err != nil {
		return nil
	}
	return new(int32(n))
}

// launched matches what a call that left a task running returns, with the
// task's id: a command started in the background or moved there later, a
// watch, or a subagent. Only the start counts: a subagent that ran to its
// end names its agentId too, after its report.
var launched = regexp.MustCompile(`\A(?:` +
	`Command (?:running in background|was manually backgrounded by user) with ID: (?P<command>[A-Za-z0-9_-]+)\. |` +
	`Command (?:was|did not complete within its \d+s timeout and was) moved to the background \(ID: (?P<moved>[A-Za-z0-9_-]+)\)|` +
	`Monitor started \(task (?P<watch>[A-Za-z0-9_-]+), (?:expires in |persistent |persistent\)|timeout \d+ms).*\)\. |` +
	`Async agent launched[^\n]*\nagentId: (?P<agent>[A-Za-z0-9_-]+))`)

// rearm is how news of a watch's time limit goes on to its end.
const rearm = `[Rr]e-arm (?:it )?(?:only )?if .*`

// stderrTold is what that news says before, of a watch with no events
// whose command wrote to its standard error.
const stderrTold = "Its command wrote to stderr, which isn't delivered as events and may mean it failed: see `.+`\\. "

// watchEnded matches the last event of a watch that Claude Code ended: at
// its time limit, for too much output, by the user, or as its WebSocket
// closed. Claude Code says of its end nothing else: the news has no status.
// What the source prints comes as events too, so only Claude Code's own
// wording, whole, counts.
var watchEnded = regexp.MustCompile(`\A\[(?:` +
	`Monitor (?:expired after [\ddhms. ]+|timed out)(?: with \d+ events? delivered)?\. ` + rearm + `|` +
	`Monitor (?:expired after [\ddhms. ]+|timed out) with no events delivered\. (?:` + stderrTold + `)?` + rearm + `|` +
	`Monitor timed out \x{2014} ` + rearm + `|` +
	`Monitor stopped(?: \x{2014} too much output \(\d+ events suppressed over \d+s\)\. .*)?|` +
	`WebSocket closed: \d+(?: (?s:.*))?|` +
	`Dropped \d+-byte frame \(exceeds \d+\); closing)\]\z`)

// told is what Claude Code keeps beside a tool's result of what the tool
// did, for its own use: of a call that started or stopped a task, its id.
type told struct {
	Command string `json:"backgroundTaskId"`
	Watch   string `json:"taskId"`
	Agent   string `json:"agentId"`
	Stopped string `json:"task_id"`
}

// readTold reads what is kept beside a result; ok is false where nothing
// is, as beside the results of calls made together.
func readTold(b json.RawMessage) (t told, ok bool) {
	if len(b) == 0 || string(b) == "null" {
		return t, false
	}
	// Of another tool, it may be of any shape: it tells of no task.
	if json.Unmarshal(b, &t) != nil {
		return told{}, true
	}
	return t, true
}

// launchedTask is the background task a call's output says it started, if
// any. Any tool may print the same words, so what is kept beside the
// result, if anything, has to name the task as well.
func launchedTask(out string, beside json.RawMessage) string {
	m := launched.FindStringSubmatch(out)
	if m == nil {
		return ""
	}
	t, ok := readTold(beside)
	for i, by := range []string{t.Command, t.Command, t.Watch, t.Agent} {
		if id := m[i+1]; id != "" && (!ok || id == by) {
			return id
		}
	}
	return ""
}

// taskStopped maps what TaskStop returns to the end of the task it stopped,
// of which Claude Code tells nothing more; nil for any other result.
func taskStopped(id string, it *apppb.Item, beside json.RawMessage) *apppb.Item {
	r := it.GetToolResult()
	if r == nil || r.Error || !strings.HasPrefix(r.Output, "{") {
		return nil
	}
	var v struct {
		Message string `json:"message"`
		Task    string `json:"task_id"`
	}
	if json.Unmarshal([]byte(r.Output), &v) != nil || v.Task == "" || !strings.HasPrefix(v.Message, "Successfully stopped task") {
		return nil
	}
	if t, ok := readTold(beside); ok && t.Stopped != v.Task {
		return nil
	}
	u := &apppb.TaskUpdate{Task: v.Task, Status: apppb.TaskStatus_TASK_STATUS_STOPPED, Summary: truncate(v.Message, maxTitle)}
	return &apppb.Item{Id: id, Kind: &apppb.Item_Task{Task: u}}
}

// compacted is what /compact prints. The compaction's own item shows it,
// so neither the command nor its output is shown again.
func compacted(out string) bool { return strings.HasPrefix(out, "Compacted") }

// skipped is a note with nothing to show.
var skipped = &apppb.Item{}

func parseOutput(text string) (string, bool, bool) {
	m := commandOutput.FindStringSubmatch(strings.TrimSpace(text))
	if m == nil {
		return "", false, false
	}
	return strings.TrimSpace(m[2]), m[1] == "stderr", true
}

func notice(id, text string, isErr bool) *apppb.Item {
	return &apppb.Item{Id: id, Kind: &apppb.Item_Notice{Notice: &apppb.Notice{Text: truncate(text, maxOutput), Error: isErr}}}
}

func compaction(id, text string) *apppb.Item {
	return &apppb.Item{Id: id, Kind: &apppb.Item_Compaction{Compaction: &apppb.Compaction{Summary: truncate(summaryOf(text), maxOutput)}}}
}

// summaryOf takes the summary out of the message Claude Code continues a
// compacted conversation with, which wraps it in instructions to the model.
// Text in another shape is kept whole.
func summaryOf(text string) string {
	_, after, ok := strings.Cut(text, "\nSummary:\n")
	if !ok {
		return text
	}
	summary, _, _ := strings.Cut(after, "\n\nIf you need specific details from before compaction")
	return strings.TrimSpace(summary)
}

// synthetic is the model Claude Code names on messages it writes itself in
// the agent's place, such as an API error that ended the turn.
const synthetic = "<synthetic>"

// noResponse is the reply Claude Code writes itself for a turn that ended
// with no reply from the model, such as one interrupted, to keep the
// conversation in turns; it says nothing to the user.
const noResponse = "No response requested."

// messageItem maps a block of an assistant message; the text of one Claude
// Code wrote itself is a notice of failure, but for its placeholder reply.
func messageItem(id, model string, b block) *apppb.Item {
	if model == synthetic && b.Type == "text" {
		if strings.TrimSpace(b.Text) == noResponse {
			return nil
		}
		return notice(id, b.Text, true)
	}
	return assistantItem(id, b)
}

// systemNote maps a system entry: the output of a command, failed or not,
// and what Claude Code tells the user, such as that it retries a reply the
// model's safeguards stopped.
func systemNote(e entry) *apppb.Item {
	var text string
	if json.Unmarshal(e.Text, &text) != nil {
		return nil
	}
	if e.Subtype == "informational" && strings.TrimSpace(text) != "" {
		return notice(e.UUID, strings.TrimSpace(text), e.Level == "warning" || e.Level == "error")
	}
	if e.Subtype != "local_command" {
		return nil
	}
	out, isErr, ok := parseOutput(text)
	if !ok || out == "" || compacted(out) {
		return nil
	}
	return notice(e.UUID, out, isErr || e.Outcome.Kind == "failed")
}
