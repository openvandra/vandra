// Package fakeagent is a stand-in coding agent that echoes prompts word by
// word and keeps transcripts as JSON lines, the way real agents keep theirs,
// for exercising sessions without a real agent.
package fakeagent

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// FailPrompt makes a turn fail.
const FailPrompt = "fail"

// WaitPrompt makes a turn run until it is stopped.
const WaitPrompt = "wait"

// LimitPrompt makes a turn stop at a plan limit that resets in LimitReset.
const LimitPrompt = "limit"

// LimitReset is how soon the limit LimitPrompt reaches resets.
const LimitReset = 2 * time.Minute

// DelegatePrefix starts a prompt that makes the agent hand the rest of it
// to a pretend subagent, which runs a pretend command, before it replies.
const DelegatePrefix = "delegate "

// SlowDelegatePrefix is DelegatePrefix with a subagent that runs ten times
// as long, long enough to be seen running.
const SlowDelegatePrefix = DelegatePrefix + "slowly "

// RunPrefix starts a prompt that makes the agent use a pretend shell tool
// on the rest of the prompt before it replies.
const RunPrefix = "run "

type Agent struct {
	// Dir holds one transcript file per session.
	Dir string
	// Delay is the pause before each word.
	Delay time.Duration
}

// line is one transcript entry. A "tool" line's text is the command; a
// "result" line's text is its output; an "interruption" line ends a turn
// that was stopped.
type line struct {
	ID     string `json:"id"`
	Role   string `json:"role"`
	Text   string `json:"text"`
	CallID string `json:"call_id,omitempty"`
	// NodeTool marks a tool line whose text is the arguments JSON; on a
	// delegate line, it is a Node tool the subagent called, with Input.
	NodeTool string `json:"node_tool,omitempty"`
	// Cwd is on user lines.
	Cwd string `json:"cwd,omitempty"`
	// Images are a user's or a result's pictures.
	Images [][]byte `json:"images,omitempty"`
	// Usage is on agent lines: what the reply pretends its model used.
	Usage *usage `json:"usage,omitempty"`
	// Delegate marks a tool line that hands its text to a subagent.
	Delegate bool `json:"delegate,omitempty"`
	// Input is a tool line's arguments, where it has any of its own.
	Input string `json:"input,omitempty"`
	// Result is a task line's: what its subagent handed back.
	Result string `json:"result,omitempty"`
	// Steps and Done are a plan line's: its steps, and how many are done.
	Steps []string `json:"steps,omitempty"`
	Done  int      `json:"done,omitempty"`
	// Task is on a result line, the background command its call left
	// running; and on a task line, the one that ended, if not its call's.
	Task string `json:"task,omitempty"`
}

// Permissions are pretend levels: the fake agent behaves the same at each.
func (Agent) Permissions() []*apppb.PermissionLevel {
	return []*apppb.PermissionLevel{
		{Id: "ask", Label: "Ask", Description: "Asks before running anything", Risk: apppb.PermissionRisk_PERMISSION_RISK_ASK},
		{Id: "full", Label: "Full access", Description: "Runs anything without asking", Risk: apppb.PermissionRisk_PERMISSION_RISK_FULL},
	}
}

// Transcript is s's own file; a fork copies the original into it.
func (a Agent) Transcript(s app.SessionRef) app.Transcript {
	return app.Transcript{Path: a.TranscriptPath(s)}
}

// TranscriptPath names a session's file after its native id, which is the
// Vandra session id for sessions started here.
func (a Agent) TranscriptPath(s app.SessionRef) string {
	native := s.Native
	if native == "" {
		native = fresh(s)
	}
	return filepath.Join(a.Dir, native+".jsonl")
}

// fresh is the native id a session starts under: its Vandra id, and
// after it was taken back, a new one each time.
func fresh(s app.SessionRef) string {
	if s.Rewinds == 0 {
		return s.ID
	}
	return fmt.Sprintf("%s-%d", s.ID, s.Rewinds)
}

func (Agent) Forks() {}

func (Agent) PrepareRewind(app.SessionRef) error { return nil }

func (a Agent) Turn(ctx context.Context, session app.SessionRef, p app.Prompt, out app.Output) (err error) {
	// As the real agents, it looks at pictures as such and is given other
	// files by their paths.
	prompt := p.Told(looked)
	var images [][]byte
	for _, f := range p.Files {
		if looked(f) {
			b, err := os.ReadFile(f.Path)
			if err != nil {
				return err
			}
			images = append(images, b)
		}
	}
	if prompt == FailPrompt {
		return errors.New("fake agent failed as asked")
	}
	out.Submitted()
	account, restrictions, _ := a.Account(ctx)
	if err := out.Account(account, restrictions); err != nil {
		return err
	}
	if session.Native == "" {
		if err := a.begin(session, out); err != nil {
			return err
		}
		session.Native = fresh(session)
	}
	if err := out.Applied(); err != nil {
		return err
	}
	commands, _ := a.Commands(ctx)
	commands = append(commands, &apppb.Command{Name: "harvest", Description: "Harvest what is ripe"})
	if err := out.Commands(commands); err != nil {
		return err
	}
	f, err := os.OpenFile(a.TranscriptPath(session), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	enc := json.NewEncoder(f)
	if err := enc.Encode(line{ID: newID(), Role: "user", Text: prompt, Cwd: session.Cwd, Images: images}); err != nil {
		return err
	}
	// A stopped turn says so, as real agents' transcripts do.
	defer func() {
		if errors.Is(err, context.Canceled) {
			err = errors.Join(err, enc.Encode(line{ID: newID(), Role: "interruption"}))
		}
	}()
	if prompt == WaitPrompt {
		<-ctx.Done()
		return ctx.Err()
	}
	if prompt == LimitPrompt {
		reset := time.Now().Add(LimitReset)
		w := &apppb.LimitWindow{Id: "five_hour", Kind: apppb.LimitKind_LIMIT_KIND_FIVE_HOUR, Label: "5 hours", UsedFraction: proto.Float64(1), Status: apppb.LimitStatus_LIMIT_STATUS_REACHED, ResetsAtMs: reset.UnixMilli()}
		if err := out.Limits([]*apppb.LimitWindow{w}); err != nil {
			return err
		}
		return errors.New("fake agent hit its usage limit, which resets at " + reset.Format(time.Kitchen))
	}
	said, allowed, err := a.asked(ctx, prompt, out)
	if err != nil {
		return err
	}
	message := "You said: " + prompt + " " + said
	if got, ok, err := a.call(ctx, enc, prompt, out); err != nil {
		return err
	} else if ok {
		message = got
	}
	cmd, run := strings.CutPrefix(prompt, RunPrefix)
	if allowed {
		cmd, run = strings.TrimPrefix(prompt, AskPrefix), true
	}
	if run {
		if err := a.run(ctx, enc, line{Role: "tool", Text: cmd}, out); err != nil {
			return err
		}
	}
	for _, cmd := range stepped(prompt) {
		if err := a.run(ctx, enc, line{Role: "tool", Text: cmd}, out); err != nil {
			return err
		}
	}
	if err := a.background(ctx, enc, prompt, out); err != nil {
		return err
	}
	if task, ok := strings.CutPrefix(prompt, SlowDelegatePrefix); ok {
		if err := a.runFor(ctx, enc, line{Role: "tool", Text: task, Delegate: true}, out, 100); err != nil {
			return err
		}
	} else if task, ok := strings.CutPrefix(prompt, DelegatePrefix); ok {
		if err := a.run(ctx, enc, line{Role: "tool", Text: task, Delegate: true}, out); err != nil {
			return err
		}
	}
	if steps := planned(prompt); len(steps) > 0 {
		if err := a.plan(ctx, enc, steps, out); err != nil {
			return err
		}
	}
	if n, ok := shots(prompt); ok {
		if err := a.shoot(ctx, enc, n, out); err != nil {
			return err
		}
	}
	reply := &apppb.Item{Id: newID()}
	var text strings.Builder
	for _, w := range pieces(prompt, message) {
		select {
		case <-ctx.Done():
		case <-time.After(a.Delay):
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		text.WriteString(w)
		reply.Kind = &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: text.String()}}
		if err := out.Live(app.Live{Item: reply}); err != nil {
			return err
		}
	}
	return enc.Encode(line{ID: reply.GetId(), Role: "agent", Text: text.String(), Usage: pretend(session, prompt, text.String())})
}

// begin binds a new session to a file named after it, copying the
// original's transcript into it for a fork.
func (a Agent) begin(s app.SessionRef, out app.Output) error {
	if err := out.Bind(fresh(s)); err != nil {
		return err
	}
	if s.ForkFrom == "" {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(a.Dir, s.ForkFrom+".jsonl"))
	if err != nil {
		return err
	}
	if s.ForkAt != "" {
		if b, err = through(b, s.ForkAt); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(a.Dir, fresh(s)+".jsonl"), b, 0o600)
}

// through keeps a transcript's lines up to the one of item at.
func through(b []byte, at string) ([]byte, error) {
	var kept []byte
	for _, raw := range bytes.SplitAfter(b, []byte("\n")) {
		kept = append(kept, raw...)
		var l line
		if json.Unmarshal(bytes.TrimSpace(raw), &l) == nil && l.ID == at {
			return kept, nil
		}
	}
	return nil, fmt.Errorf("fake: no item %s to fork at", at)
}

// run pretends to run cmd: it shows the call, waits, then the result.
func (a Agent) run(ctx context.Context, enc *json.Encoder, call line, out app.Output) error {
	return a.runFor(ctx, enc, call, out, 10)
}

// runFor is run, waiting delays times Delay for the result.
func (a Agent) runFor(ctx context.Context, enc *json.Encoder, call line, out app.Output, delays time.Duration) error {
	call.ID = newID()
	if call.CallID == "" {
		call.CallID = newID()
	}
	cmd := call.Text
	if err := out.Live(app.Live{Item: item(call)}); err != nil {
		return err
	}
	if err := enc.Encode(call); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(delays * a.Delay):
	}
	result := line{ID: newID(), Role: "result", Text: "ran: " + cmd, CallID: call.CallID}
	if err := out.Live(app.Live{Item: item(result)}); err != nil {
		return err
	}
	return enc.Encode(result)
}

func (Agent) Project(b []byte) ([]*apppb.Item, error) {
	var l line
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, err
	}
	if it := item(l); it.Kind != nil {
		items := []*apppb.Item{it}
		if u := l.Usage; u != nil {
			items = append(items, &apppb.Item{Id: "usage:" + l.ID, Kind: &apppb.Item_Usage{Usage: &apppb.Usage{
				Input: u.Input, CacheRead: u.Cached, Output: u.Output,
			}}})
		}
		return items, nil
	}
	return nil, fmt.Errorf("fakeagent: unknown role %q", l.Role)
}

func item(l line) *apppb.Item {
	it := &apppb.Item{Id: l.ID}
	switch l.Role {
	case "user":
		u := &apppb.UserMessage{Text: l.Text}
		for _, b := range l.Images {
			u.Images = append(u.Images, &apppb.Image{Data: b})
		}
		it.Kind = &apppb.Item_User{User: u}
	case "agent":
		it.Kind = &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: l.Text}}
	case "tool":
		c := &apppb.ToolCall{CallId: l.CallID, Tool: "Shell", Title: l.Text, Kind: apppb.ToolKind_TOOL_KIND_EXECUTE}
		switch {
		case l.Delegate:
			c.Tool, c.Kind = "Subagent", apppb.ToolKind_TOOL_KIND_DELEGATE
		case l.NodeTool != "":
			c.Tool, c.Title, c.NodeTool = l.NodeTool, l.NodeTool, l.NodeTool
			c.Input, c.Kind = l.Text, apppb.ToolKind_TOOL_KIND_UNSPECIFIED
		}
		if l.Input != "" && !l.Delegate {
			c.Input = l.Input
		}
		it.Kind = &apppb.Item_ToolCall{ToolCall: c}
	case "plan":
		it.Kind = &apppb.Item_Plan{Plan: planOf(l)}
	case "task":
		it.Kind = &apppb.Item_Task{Task: &apppb.TaskUpdate{
			Task: cmp.Or(l.Task, l.CallID), Call: l.CallID, Status: apppb.TaskStatus_TASK_STATUS_COMPLETED,
			Summary: l.Text, Result: l.Result, Tokens: 54277, ToolUses: 9, DurationMs: 39660,
		}}
	case "interruption":
		it.Kind = &apppb.Item_Interruption{Interruption: &apppb.Interruption{}}
	case "compaction":
		it.Kind = &apppb.Item_Compaction{Compaction: &apppb.Compaction{Summary: l.Text}}
	case "result":
		r := &apppb.ToolResult{CallId: l.CallID, Output: l.Text, Task: l.Task}
		for _, b := range l.Images {
			r.Images = append(r.Images, &apppb.Image{Data: b})
		}
		it.Kind = &apppb.Item_ToolResult{ToolResult: r}
	}
	return it
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// looked says whether the agent looks at f as a picture.
func looked(f app.File) bool {
	switch f.MediaType {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	}
	return false
}
