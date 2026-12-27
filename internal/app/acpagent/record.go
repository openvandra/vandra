package acpagent

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acp"
	"github.com/openvandra/vandra/internal/apppb"
)

const (
	transcriptsDir = "transcripts"
	// maxText bounds a message's text kept, and maxInput and maxOutput a
	// tool call's input and output shown.
	maxText   = 4 << 20
	maxInput  = 64 << 10
	maxOutput = 256 << 10
)

// The kinds of transcript line.
const (
	lineUser        = "user"
	lineAgent       = "agent"
	lineThought     = "thought"
	lineTool        = "tool"
	linePlan        = "plan"
	lineStop        = "stop"
	lineInterrupted = "interrupted"
	// lineCompaction is where the agent compacted the session, as asked.
	lineCompaction = "compaction"
)

// line is one entry of a session's transcript: what the agent said, as
// ACP put it, a chunked message whole and a tool call with its updates
// merged.
type line struct {
	ID      string              `json:"id"`
	At      int64               `json:"at,omitempty"`
	Account string              `json:"account,omitempty"`
	Kind    string              `json:"kind"`
	Text    string              `json:"text,omitempty"`
	Images  []image             `json:"images,omitempty"`
	Tool    *acp.SessionUpdate  `json:"tool,omitempty"`
	Plan    []acp.PlanEntry     `json:"plan,omitempty"`
	Stop    *acp.PromptResponse `json:"stop,omitempty"`
	// Window is a stop line's context window, in tokens, where the agent
	// said, and Used what it held as the turn ended.
	Window int64 `json:"window,omitempty"`
	Used   int64 `json:"used,omitempty"`
	// Model and Cwd are a stop line's model in force and folder.
	Model string `json:"model,omitempty"`
	Cwd   string `json:"cwd,omitempty"`
	// Only a turn run at the default records its confirmed value.
	DefaultEffort string `json:"defaultEffort,omitempty"`
}

type image struct {
	MimeType string `json:"mimeType"`
	Data     []byte `json:"data"`
}

// Transcript is the session's file in the plugin's directory.
func (a *Agent) Transcript(s app.SessionRef) app.Transcript {
	native := s.Native
	if native == "" {
		native = s.ID
	}
	path := a.transcriptPath(native)
	if s.Native != "" {
		a.fill(s, path)
	}
	return app.Transcript{Path: path}
}

func (a *Agent) transcriptPath(native string) string {
	return SavedTranscript(a.cfg.transcriptRoot(), native).Path
}

// SavedTranscript locates an existing recording without asking the agent to replay it.
func SavedTranscript(dir, native string) app.Transcript {
	return app.Transcript{Path: filepath.Join(dir, transcriptsDir, fileName(native)+".jsonl")}
}

// RecordingAccount reads the first line of path to determine which account
// recorded it. Legacy recordings without an account field belong to the
// default login (""). Returns ("", false) if path does not exist or is empty.
func RecordingAccount(path string) (account string, exists bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer func() { _ = f.Close() }()
	r := bufio.NewReaderSize(f, 64<<10)
	raw, err := r.ReadBytes('\n')
	if (err != nil && !errors.Is(err, io.EOF)) || len(raw) == 0 {
		return "", false
	}
	var hdr struct {
		Account string `json:"account"`
	}
	if json.Unmarshal(raw, &hdr) != nil {
		return "", true
	}
	return hdr.Account, true
}

// continuedDefault checks only the last complete stop. An older, partial
// or oversized record cannot vouch for the current session settings.
func (a *Agent) continuedDefault(native, model, effort string) bool {
	f, err := os.Open(a.transcriptPath(native))
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || info.Size() == 0 {
		return false
	}
	buf := make([]byte, min(info.Size(), 64<<10))
	if _, err := f.ReadAt(buf, info.Size()-int64(len(buf))); err != nil || buf[len(buf)-1] != '\n' {
		return false
	}
	buf = buf[:len(buf)-1]
	start := bytes.LastIndexByte(buf, '\n') + 1
	if start == 0 && info.Size() > int64(len(buf)+1) {
		return false
	}
	var last line
	return json.Unmarshal(buf[start:], &last) == nil && last.Kind == lineStop &&
		last.Account == a.cfg.AccountID && last.Model == model && last.DefaultEffort == effort
}

// fileName is native as a file's name: itself where it is plainly one,
// its digest otherwise.
func fileName(native string) string {
	plain := native != "" && len(native) <= 128 && native[0] != '.'
	for _, r := range native {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '-' && r != '_' && r != '.' {
			plain = false
			break
		}
	}
	if plain {
		return native
	}
	sum := sha256.Sum256([]byte(native))
	return hex.EncodeToString(sum[:16])
}

// Project turns a line into items.
func (a *Agent) Project(b []byte) ([]*apppb.Item, error) { return ProjectLine(b) }

func ProjectLine(b []byte) ([]*apppb.Item, error) {
	var l line
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, err
	}
	return project(l)
}

func project(l line) ([]*apppb.Item, error) {
	it := &apppb.Item{Id: l.ID, AtMs: l.At}
	switch l.Kind {
	case lineUser:
		u := &apppb.UserMessage{Text: l.Text}
		for _, im := range l.Images {
			u.Images = append(u.Images, &apppb.Image{Data: im.Data})
		}
		it.Kind = &apppb.Item_User{User: u}
	case lineAgent:
		it.Kind = &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: l.Text}}
	case lineThought:
		it.Kind = &apppb.Item_Reasoning{Reasoning: &apppb.Reasoning{Text: l.Text}}
	case lineTool:
		if l.Tool == nil {
			return nil, fmt.Errorf("acpagent: tool line %s without a tool", l.ID)
		}
		items := []*apppb.Item{{Id: l.ID, AtMs: l.At, Kind: &apppb.Item_ToolCall{ToolCall: toolCall(*l.Tool)}}}
		if r := toolResult(*l.Tool); r != nil {
			items = append(items, &apppb.Item{Id: l.ID + ":result", AtMs: l.At, Kind: &apppb.Item_ToolResult{ToolResult: r}})
		}
		return items, nil
	case linePlan:
		it.Kind = &apppb.Item_Plan{Plan: plan(l.Plan)}
	case lineStop:
		return stopItems(l), nil
	case lineInterrupted:
		it.Kind = &apppb.Item_Interruption{Interruption: &apppb.Interruption{}}
	case lineCompaction:
		it.Kind = &apppb.Item_Compaction{Compaction: &apppb.Compaction{}}
	default:
		return nil, fmt.Errorf("acpagent: unknown line kind %q", l.Kind)
	}
	return []*apppb.Item{it}, nil
}

func stopItems(l line) []*apppb.Item {
	var items []*apppb.Item
	if l.Stop == nil {
		return nil
	}
	switch l.Stop.StopReason {
	case acp.StopMaxTokens, acp.StopMaxTurns, acp.StopRefusal:
		items = append(items, &apppb.Item{Id: l.ID + ":notice", AtMs: l.At, Kind: &apppb.Item_Notice{Notice: &apppb.Notice{
			Text: stopText[l.Stop.StopReason], Error: true,
		}}})
	}
	// ACP does not say whether its input counts what was read from or
	// written to the cache: the numbers are as the agent gives them.
	if u := l.Stop.Usage; u != nil {
		items = append(items, &apppb.Item{Id: l.ID + ":usage", AtMs: l.At, Kind: &apppb.Item_Usage{Usage: &apppb.Usage{
			Input: u.InputTokens, CacheRead: u.CachedReadTokens, CacheWrite: u.CachedWriteTokens, Output: billableOutput(u), Window: l.Window,
		}}})
	}
	return items
}

var stopText = map[string]string{
	acp.StopMaxTokens: "The agent stopped: the model reached its token limit.",
	acp.StopMaxTurns:  "The agent stopped: it reached its limit of requests for a turn.",
	acp.StopRefusal:   "The agent refused to go on.",
}

func toolCall(t acp.SessionUpdate) *apppb.ToolCall {
	c := &apppb.ToolCall{CallId: t.ToolCallID, Title: deref(t.Title), Tool: deref(t.Kind)}
	if c.Tool == "" {
		c.Tool = "tool"
	}
	c.Kind = toolKinds[deref(t.Kind)]
	if len(t.RawInput) > 0 && string(t.RawInput) != "null" {
		c.Input, c.InputTruncated = cut(string(t.RawInput), maxInput)
	}
	for _, x := range t.ToolContent() {
		if x.Type == "diff" && x.Path != "" {
			c.Changes = append(c.Changes, change(x))
		}
	}
	return c
}

var toolKinds = map[string]apppb.ToolKind{
	"read":    apppb.ToolKind_TOOL_KIND_READ,
	"edit":    apppb.ToolKind_TOOL_KIND_EDIT,
	"delete":  apppb.ToolKind_TOOL_KIND_EDIT,
	"move":    apppb.ToolKind_TOOL_KIND_EDIT,
	"search":  apppb.ToolKind_TOOL_KIND_SEARCH,
	"execute": apppb.ToolKind_TOOL_KIND_EXECUTE,
	"fetch":   apppb.ToolKind_TOOL_KIND_FETCH,
}

// change is a diff as a file change: an add's content, or an update as
// its old lines replaced by its new.
func change(x acp.ToolCallContent) *apppb.FileChange {
	fc := &apppb.FileChange{Path: x.Path}
	if x.OldText == nil {
		fc.Kind = apppb.FileChangeKind_FILE_CHANGE_KIND_ADD
		fc.Diff, fc.DiffTruncated = cut(x.NewText, maxOutput)
		return fc
	}
	fc.Kind = apppb.FileChangeKind_FILE_CHANGE_KIND_UPDATE
	old, now := lines(*x.OldText), lines(x.NewText)
	var b strings.Builder
	fmt.Fprintf(&b, "--- a/%s\n+++ b/%s\n@@ -1,%d +1,%d @@\n", x.Path, x.Path, len(old), len(now))
	for _, l := range old {
		b.WriteString("-" + l + "\n")
	}
	for _, l := range now {
		b.WriteString("+" + l + "\n")
	}
	fc.Diff, fc.DiffTruncated = cut(b.String(), maxOutput)
	return fc
}

func lines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

// runningResult reflects the latest ACP snapshot. Each update replaces
// the previous content, so appending across updates would duplicate it.
func runningResult(t acp.SessionUpdate) *apppb.ToolResult {
	var out app.RunningOutput
	wrote := false
	for _, x := range t.ToolContent() {
		if x.Type == "content" && x.Content != nil && x.Content.Type == "text" && x.Content.Text != "" {
			if wrote {
				out.Add("\n")
			}
			out.Add(x.Content.Text)
			wrote = true
		}
	}
	if !wrote {
		if len(t.RawOutput) == 0 || string(t.RawOutput) == "null" {
			return nil
		}
		out.Add(string(t.RawOutput))
	}
	return out.Result(t.ToolCallID)
}

// toolResult is a finished call's outcome; nil while it runs.
func toolResult(t acp.SessionUpdate) *apppb.ToolResult {
	status := deref(t.Status)
	if status != acp.ToolCompleted && status != acp.ToolFailed {
		return nil
	}
	r := &apppb.ToolResult{CallId: t.ToolCallID, Error: status == acp.ToolFailed}
	var text []string
	for _, x := range t.ToolContent() {
		if x.Type != "content" || x.Content == nil {
			continue
		}
		switch x.Content.Type {
		case "text":
			text = append(text, x.Content.Text)
		case "image":
			if b, err := decodeBase64(x.Content.Data); err == nil {
				r.Images = append(r.Images, &apppb.Image{Data: b})
			}
		}
	}
	out := strings.Join(text, "\n")
	if out == "" && len(t.RawOutput) > 0 && string(t.RawOutput) != "null" {
		out = string(t.RawOutput)
	}
	r.Output, r.OutputTruncated = cut(out, maxOutput)
	return r
}

func plan(entries []acp.PlanEntry) *apppb.Plan {
	p := &apppb.Plan{Whole: true}
	for _, e := range entries {
		st := apppb.PlanStatus_PLAN_STATUS_PENDING
		switch e.Status {
		case "in_progress":
			st = apppb.PlanStatus_PLAN_STATUS_IN_PROGRESS
		case "completed":
			st = apppb.PlanStatus_PLAN_STATUS_COMPLETED
		}
		p.Steps = append(p.Steps, &apppb.PlanStep{Text: e.Content, Status: st})
	}
	return p
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// cut keeps at most n bytes of s, whole characters, saying if it cut.
func cut(s string, n int) (string, bool) {
	if len(s) <= n {
		return s, false
	}
	s = s[:n]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s, true
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
