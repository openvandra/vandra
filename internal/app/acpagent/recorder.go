package acpagent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acp"
	"github.com/openvandra/vandra/internal/apppb"
)

const (
	// maxTools bounds the tool calls of a turn followed at once.
	maxTools = 256
	// maxMessageImages bounds the pictures a replayed message keeps; their
	// bytes are bounded by maxImages, as a prompt's are.
	maxMessageImages = 64
)

// recorder writes a session's updates to its transcript as whole lines
// and, in a turn, shows them to out as they come. Updates come from one
// goroutine; permit may run alongside.
type recorder struct {
	a         *Agent
	w         io.Writer
	out       app.Output // nil while loading or awaiting Reattach
	turnCtx   context.Context
	offered   []app.Tool
	mcpServer string

	mu sync.Mutex
	// id is a turn's session, and prompting says its prompt was sent.
	id        string
	prompting bool
	// skipWrites is how many transcript writes to skip during replay because
	// an earlier Node already wrote them to disk before detaching.
	skipWrites int
	msg        *line // the message being written
	tools      map[string]*line
	running    map[string]bool
	order      []string
	window     int64
	used       int64
	// model and cwd are the turn's, for its stop line.
	model, cwd string
	err        error
	// level is one chosen while the turn ran, if any.
	level string
	// compaction is the line of the compaction the turn is, if it is one,
	// written once it has ended.
	compaction *line
	// pendingUser holds the user prompt line until the agent accepts the
	// prompt (produces an update, asks permission, or finishes without error)
	// so zero-output failures—including across detach/reattach—leave the turn
	// unrecorded.
	pendingUser    *line
	measureUserEnd func() int64
	onUserWritten  func(int64)
}

func (r *recorder) attach(ctx context.Context, out app.Output) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.turnCtx = ctx
	r.out = out
	out.Alive()
	if r.compaction != nil {
		r.live(*r.compaction)
	}
	if r.msg != nil {
		r.live(*r.msg)
	}
	for _, id := range r.order {
		if l := r.tools[id]; l != nil {
			r.live(*l)
		}
	}
}

func (r *recorder) setLevel(level string) {
	r.mu.Lock()
	r.level = level
	r.mu.Unlock()
}

func newRecorder(a *Agent, w io.Writer, out app.Output) *recorder {
	return &recorder{a: a, w: w, out: out, tools: map[string]*line{}, running: map[string]bool{}}
}

func now() int64 { return time.Now().UnixMilli() }

func (r *recorder) write(l line) {
	if r.skipWrites > 0 {
		r.skipWrites--
		return
	}
	if r.err != nil {
		return
	}
	if r.a != nil && r.a.cfg.AccountID != "" {
		l.Account = r.a.cfg.AccountID
	}
	b, err := json.Marshal(l)
	if err == nil {
		_, err = r.w.Write(append(b, '\n'))
	}
	r.err = err
}

func (r *recorder) live(l line) {
	if r.out == nil || r.skipWrites > 0 {
		return
	}
	items, err := project(l)
	if err != nil {
		return
	}
	// Running output belongs only to the live log. The final result
	// replaces it under the same id, including after reattachment.
	if l.Tool != nil {
		var progress *apppb.ToolResult
		if deref(l.Tool.Status) == acp.ToolInProgress {
			progress = runningResult(*l.Tool)
		}
		switch {
		case progress != nil:
			items = append(items, &apppb.Item{Id: l.ID + ":result", AtMs: l.At,
				Kind: &apppb.Item_ToolResult{ToolResult: progress}})
			r.running[l.ID] = true
		case len(items) > 1:
			delete(r.running, l.ID)
		default:
			// The agent can clear the output or pause for permission.
			r.withdraw(l.ID)
		}
	}
	for _, it := range items {
		if err := r.out.Live(app.Live{Item: it}); err != nil && r.err == nil {
			r.err = err
		}
	}
}

func (r *recorder) setPendingUser(l line, measure func() int64, onWritten func(int64)) {
	r.mu.Lock()
	r.pendingUser = &l
	r.measureUserEnd = measure
	r.onUserWritten = onWritten
	r.mu.Unlock()
}

func (r *recorder) flushPendingUser() {
	r.mu.Lock()
	cb := r.flushPendingUserLocked()
	r.mu.Unlock()
	if cb != nil {
		cb()
	}
}

func (r *recorder) flushPendingUserLocked() func() {
	if r.pendingUser == nil {
		return nil
	}
	u := *r.pendingUser
	measure := r.measureUserEnd
	cb := r.onUserWritten
	r.pendingUser = nil
	r.measureUserEnd = nil
	r.onUserWritten = nil
	r.write(u)
	if r.err != nil || cb == nil {
		return nil
	}
	var off int64
	if measure != nil {
		off = measure()
	}
	return func() { cb(off) }
}

func (r *recorder) update(u acp.SessionUpdate) {
	var onUserWritten func()
	defer func() {
		if onUserWritten != nil {
			onUserWritten()
		}
	}()
	r.mu.Lock()
	defer r.mu.Unlock()
	// Before its prompt, a turn's session belongs to no turn of the
	// agent's: one it begins by itself is stopped.
	if r.out != nil && !r.prompting && unasked(u.SessionUpdate) {
		r.a.stopUnasked(r.id, u.SessionUpdate)
		return
	}
	if r.out != nil {
		r.out.Alive()
	}
	switch u.SessionUpdate {
	case acp.UpdateUserChunk:
		// A turn wrote its prompt itself; only a load replays prompts.
		if r.out == nil && !r.prompting {
			r.chunk(lineUser, u)
		}
	case acp.UpdateAgentChunk:
		onUserWritten = r.flushPendingUserLocked()
		r.chunk(lineAgent, u)
	case acp.UpdateThoughtChunk:
		onUserWritten = r.flushPendingUserLocked()
		r.chunk(lineThought, u)
	case acp.UpdateToolCall, acp.UpdateToolCallDelta:
		onUserWritten = r.flushPendingUserLocked()
		r.tool(u)
	case acp.UpdatePlan:
		onUserWritten = r.flushPendingUserLocked()
		r.endMessage()
		l := line{ID: newID(), At: now(), Kind: linePlan, Plan: u.Entries}
		r.write(l)
		r.live(l)
	case acp.UpdateUsage:
		onUserWritten = r.flushPendingUserLocked()
		if u.Size > 0 {
			r.window = u.Size
		}
		if u.Used > 0 {
			r.used = u.Used
		}
	case acp.UpdateCommands:
		if r.out != nil {
			if err := r.out.Commands(commandsOf(u.AvailableCommands)); err != nil && r.err == nil {
				r.err = err
			}
		}
	case acp.UpdateMode:
		if r.out != nil {
			r.moved(u.CurrentModeID)
		}
	}
}

// chunk adds a message chunk, ending the message before it if of another
// kind. A message's images are kept; other content is left out.
func (r *recorder) chunk(kind string, u acp.SessionUpdate) {
	c, ok := u.Chunk()
	if !ok {
		return
	}
	if r.msg != nil && r.msg.Kind != kind {
		r.endMessage()
	}
	if r.msg == nil {
		r.msg = &line{ID: newID(), At: now(), Kind: kind}
	}
	switch c.Type {
	case "text":
		if len(r.msg.Text)+len(c.Text) <= maxText {
			r.msg.Text += c.Text
		}
	case "image":
		if b, err := decodeBase64(c.Data); err == nil && kind == lineUser && r.roomFor(len(b)) {
			r.msg.Images = append(r.msg.Images, image{MimeType: c.MimeType, Data: b})
		}
	case "resource_link":
		if len(r.msg.Text)+len(c.URI) <= maxText {
			r.msg.Text += c.URI
		}
	}
	if kind != lineUser {
		r.live(*r.msg)
	}
}

// roomFor says whether the message being written keeps another picture
// of size bytes.
func (r *recorder) roomFor(size int) bool {
	if size == 0 || len(r.msg.Images) >= maxMessageImages {
		return false
	}
	used := 0
	for _, im := range r.msg.Images {
		used += len(im.Data)
	}
	return used+size <= maxImages
}

func (r *recorder) endMessage() {
	if r.msg == nil {
		return
	}
	r.write(*r.msg)
	r.msg = nil
}

// tool follows a tool call, writing it once it has finished.
func (r *recorder) tool(u acp.SessionUpdate) {
	r.endMessage()
	l := r.tools[u.ToolCallID]
	if l == nil {
		if len(r.tools) >= maxTools {
			r.endTool(r.order[0])
		}
		l = &line{ID: newID(), At: now(), Kind: lineTool, Tool: &acp.SessionUpdate{SessionUpdate: acp.UpdateToolCall, ToolCallID: u.ToolCallID}}
		r.tools[u.ToolCallID] = l
		r.order = append(r.order, u.ToolCallID)
	}
	merge(l.Tool, u)
	r.live(*l)
	if s := deref(l.Tool.Status); s == acp.ToolCompleted || s == acp.ToolFailed {
		r.endTool(u.ToolCallID)
	}
}

func (r *recorder) withdraw(id string) {
	if !r.running[id] {
		return
	}
	delete(r.running, id)
	if err := r.out.Live(app.Live{Replaces: id + ":result"}); err != nil && r.err == nil {
		r.err = err
	}
}

func (r *recorder) endTool(id string) {
	l := r.tools[id]
	if l == nil {
		return
	}
	r.withdraw(l.ID)
	delete(r.tools, id)
	for i, k := range r.order {
		if k == id {
			r.order = append(r.order[:i], r.order[i+1:]...)
			break
		}
	}
	r.write(*l)
}

// merge applies an update's fields to the tool call it updates.
func merge(t *acp.SessionUpdate, u acp.SessionUpdate) {
	if u.Title != nil {
		t.Title = u.Title
	}
	if u.Kind != nil {
		t.Kind = u.Kind
	}
	if u.Status != nil {
		t.Status = u.Status
	}
	if u.Content != nil {
		t.Content = u.Content
	}
	if u.Locations != nil {
		t.Locations = u.Locations
	}
	if u.RawInput != nil {
		t.RawInput = u.RawInput
	}
	if u.RawOutput != nil {
		t.RawOutput = u.RawOutput
	}
}

// finish writes what is still open: the message, and the tool calls that
// never finished, as they were.
func (r *recorder) finish() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.endMessage()
	for len(r.order) > 0 {
		r.endTool(r.order[0])
	}
	return r.err
}

// compacting shows the turn as the compaction under id.
func (r *recorder) compacting(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.compaction = &line{ID: id, At: now(), Kind: lineCompaction}
	r.live(*r.compaction)
}

// prompt marks the turn's prompt sent: a cancel for a turn the agent
// began by itself goes out before it, or not at all.
func (r *recorder) prompt(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.id, r.prompting = id, true
}

// stop writes how the turn ended.
func (r *recorder) stop(res acp.PromptResponse, interrupted bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.compaction != nil && !interrupted && res.StopReason == acp.StopEndTurn {
		r.write(*r.compaction)
	}
	if interrupted {
		r.write(line{ID: newID(), At: now(), Kind: lineInterrupted})
	}
	if res.StopReason != "" {
		res := res
		stop := line{
			ID: newID(), At: now(), Kind: lineStop, Stop: &res,
			Window: r.window, Used: r.used,
			Model: r.model, Cwd: r.cwd,
		}
		// What it held as it compacted is no measure of what it holds now.
		if r.compaction != nil {
			stop.Used = 0
		}
		r.write(stop)
	}
	return r.err
}

func (r *recorder) moved(mode string) {
	for level, m := range r.a.Modes {
		if m == mode {
			if err := r.out.Moved(level); err != nil && r.err == nil {
				r.err = err
			}
			return
		}
	}
}

// permit asks the person following the turn, by the agent's own options.
func (r *recorder) permit(ctx context.Context, q acp.RequestPermissionRequest) (acp.Outcome, error) {
	r.flushPendingUser()
	r.mu.Lock()
	out, turnCtx, level, prompting := r.out, r.turnCtx, r.level, r.prompting
	r.mu.Unlock()
	if out == nil {
		return acp.Outcome{}, nil
	}
	call := q.ToolCall
	// These tools still pass through the Node's checks in Output.Call;
	// agy asks for them even in default mode.
	if id := allowOnce(q); prompting && id != "" && nodeTool(call, r.mcpServer, r.offered) {
		return acp.Outcome{OptionID: id}, nil
	}
	if id := allowOnce(q); level != "" && id != "" && r.a.allows(level, call) {
		return acp.Outcome{OptionID: id}, nil
	}
	askCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	if turnCtx != nil {
		if turnCtx.Err() != nil {
			if errors.Is(context.Cause(turnCtx), app.ErrDetached) {
				return acp.Outcome{}, app.ErrDetached
			}
			return acp.Outcome{}, turnCtx.Err()
		}
		stop := context.AfterFunc(turnCtx, func() { cancel(context.Cause(turnCtx)) })
		defer stop()
	}
	p := &apppb.Permission{Tool: deref(call.Kind), Title: deref(call.Title), Detail: "**" + r.a.cfg.Name + "** asks to go on."}
	if p.Tool == "" {
		p.Tool = "tool"
	}
	if len(call.RawInput) > 0 && string(call.RawInput) != "null" {
		p.Input, p.InputTruncated = cut(string(call.RawInput), maxInput)
	}
	reject := ""
	for _, o := range q.Options {
		// Only a one-time grant is eligible for automatic approval.
		kind := apppb.OptionKind_OPTION_KIND_UNSPECIFIED
		switch o.Kind {
		case acp.AllowOnce:
			kind = apppb.OptionKind_OPTION_KIND_ALLOW_ONCE
		case acp.RejectOnce, acp.RejectAlways:
			kind = apppb.OptionKind_OPTION_KIND_REJECT
			if reject == "" {
				reject = o.OptionID
			}
		}
		p.Options = append(p.Options, &apppb.Option{Id: o.OptionID, Label: o.Name, Kind: kind})
	}
	ans, err := out.Ask(askCtx, &apppb.Request{Id: "acp:" + call.ToolCallID, Call: call.ToolCallID, Kind: &apppb.Request_Permission{Permission: p}})
	if errors.Is(context.Cause(askCtx), app.ErrDetached) {
		return acp.Outcome{}, app.ErrDetached
	}
	if err != nil {
		return acp.Outcome{}, err
	}
	for _, o := range q.Options {
		if o.OptionID == ans.Option {
			return acp.Outcome{OptionID: o.OptionID}, nil
		}
	}
	// Declined without one of its options: the agent's own rejection.
	return acp.Outcome{OptionID: reject}, nil
}

func decodeBase64(s string) ([]byte, error) {
	if len(s) > base64.StdEncoding.EncodedLen(maxText) {
		return nil, errors.New("acpagent: image too large")
	}
	return base64.StdEncoding.DecodeString(s)
}
