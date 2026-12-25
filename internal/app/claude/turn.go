package claude

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
)

const (
	// streamInterval coalesces streamed text: each update resends the whole
	// item.
	streamInterval = 40 * time.Millisecond
	// interruptGrace bounds waiting for Claude Code to end an interrupted
	// turn before killing it.
	interruptGrace = 10 * time.Second
	// maxLiveText bounds the streamed text of one item; the transcript keeps
	// the rest.
	maxLiveText = 256 << 10
	maxError    = 500
)

func (a *Agent) Turn(ctx context.Context, s app.SessionRef, prompt app.Prompt, out app.Output) error {
	return a.turn(ctx, s, prompt, out, true)
}

// ExecutionReceipts: a turn's receipt is drawn for it and kept beside its
// process's holder.
func (a *Agent) ExecutionReceipts() {}

// turn runs a turn; receipted, acknowledged with an execution receipt, as
// a compaction is not.
func (a *Agent) turn(ctx context.Context, s app.SessionRef, prompt app.Prompt, out app.Output, receipted bool) error {
	message, err := content(prompt)
	if err != nil {
		return err
	}
	needBind := s.Native == ""
	if needBind {
		s.Native = native(s)
	}
	p, err := a.acquire(ctx, s)
	if err != nil {
		return err
	}
	defer a.release(s)
	// A process not signed in has an account of nothing; saying so would
	// make the agent ready.
	if s.Provider == nil && !p.accountReported && !signedOut(p.init) {
		if err := out.Account(p.account, nil); err != nil {
			return err
		}
		p.accountReported = true
	}
	// A process kept from an earlier turn may run at another level.
	if err := p.setMode(ctx, mode(s)); err != nil {
		return err
	}
	if needBind {
		// Bound after Claude Code initialized the session, before the first
		// prompt is sent, so a failed start or fork leaves ForkFrom intact.
		if err := out.Bind(s.Native); err != nil {
			return err
		}
	}
	frames, commands, owed, stop := p.listen()
	defer stop()
	if commands != nil {
		if err := out.Commands(commands); err != nil {
			return err
		}
	}
	// What a Node attaching later catches up on starts with this turn.
	p.markWoken(false)
	p.working()
	if err := p.h.Mark(); err != nil {
		_ = a.forget(s)
		p.kill()
		return fmt.Errorf("claude: %w", err)
	}
	// The turn is acknowledged with its receipt, a compaction with none,
	// before anything of it is sent.
	if receipted {
		err = a.acknowledge(s, out)
	} else {
		err = a.forget(s)
	}
	if err != nil {
		_ = a.forget(s)
		p.rest(err)
		return err
	}
	stopServing := p.serve(ctx, out, nil)
	defer stopServing()
	out.Submitted()
	input := userFrame(s.Native, message)
	if err := p.send(input); err != nil {
		_ = a.forget(s)
		p.kill()
		return err
	}
	p.takeSteers()
	t := newTurn(ctx, p, out, mode(s), s.Native)
	t.owed = owed
	t.inputID = input["uuid"].(string)
	err = a.follow(t, s, frames)
	a.ended(ctx, s, err)
	p.rest(err)
	return err
}

func newTurn(ctx context.Context, p *process, out app.Output, mode, native string) *turn {
	return &turn{ctx: ctx, p: p, out: out, mode: mode, native: native, frames: map[string]int{}, asks: map[string]context.CancelFunc{}}
}

// follow maps the turn's frames until it ends. A Node stopping for a while
// lets go of Claude Code, which carries on with the turn.
func (a *Agent) follow(t *turn, s app.SessionRef, frames <-chan frame) error {
	ctx, p, out := t.ctx, t.p, t.out
	defer t.stopAsks()
	tick := time.NewTicker(streamInterval)
	defer tick.Stop()
	cancelled := ctx.Done()
	var grace <-chan time.Time
	for {
		select {
		case f := <-frames:
			// Claude Code says nothing while a tool runs; any frame shows
			// it is not stuck.
			out.Alive()
			done, err := t.handle(f)
			switch {
			case !done && err != nil:
				p.failed()
				return err
			case done && err == app.ErrTurnStopped:
				return err
			case done && err != nil:
				// The Node shows cancellation from the turn context. Keep
				// an explicit OAuth denial received during interrupt grace.
				err = a.turnFailure(s, f, err)
				if grace != nil && !errors.Is(err, app.ErrOAuthRevoked) && !errors.Is(err, app.ErrOAuthExpired) {
					return ctx.Err()
				}
				return err
			case done:
				a.learnWindow(s, t, f)
				return nil
			}
		case <-tick.C:
			if err := t.flush(); err != nil {
				p.failed()
				return err
			}
		case <-cancelled:
			if errors.Is(context.Cause(ctx), app.ErrDetached) {
				a.letGo(s, p)
				return context.Cause(ctx)
			}
			cancelled = nil
			grace = time.After(interruptGrace)
			go func() { _, _ = p.control(context.Background(), map[string]any{"subtype": "interrupt"}) }()
		case <-grace:
			p.kill()
			return ctx.Err()
		case <-p.done:
			if grace != nil {
				return ctx.Err()
			}
			return fmt.Errorf("claude: exited before the turn ended: %w", errors.Join(app.ErrTransient, p.err))
		}
	}
}

// turn maps one turn's frames to live items.
type turn struct {
	ctx    context.Context
	p      *process
	out    app.Output
	mode   string         // the permission mode the turn starts in
	native string         // Claude Code's id for the session
	model  string         // model of the latest main assistant message
	msg    string         // id of the message being streamed
	frames map[string]int // finished blocks seen per message id
	block  *partial
	// asks cancels pending permission requests by Claude's request id.
	asks   map[string]context.CancelFunc
	askers sync.WaitGroup
	// stopped is set once the user denied a request and asked to stop.
	stopped atomic.Bool
	// caughtUp is set for a turn an earlier Node started, whose frames
	// from the start are seen again: answered holds the requests that
	// Node answered.
	caughtUp bool
	answered map[string]bool
	// owed counts the turns Claude Code began on its own whose results
	// come before this turn's.
	owed    int
	inputID string
	queued  bool
	// retrying and compacting say a retry or a compaction shows live.
	retrying, compacting bool
}

// partial is a text or thinking block being streamed, under a temporary id
// until its finished frame names its transcript id.
type partial struct {
	id        string
	reasoning bool
	text      strings.Builder
	dirty     bool
}

func blockID(msg string, index int) string { return msg + "/" + strconv.Itoa(index) }

// handle processes one frame and reports whether the turn has ended.
func (t *turn) handle(f frame) (bool, error) {
	if f.steered != nil {
		return false, t.out.Live(app.Live{Item: f.steered})
	}
	if f.Parent != nil && *f.Parent != "" {
		return false, nil // subagent output stays in its own transcript
	}
	if err := t.follow(f); err != nil {
		return false, err
	}
	// Claude Code can take our input between steps of the last pending
	// turn. Its result then answers both. A queued command alone may
	// still run separately.
	lifecycle := f.Type == "command_lifecycle" && t.inputID != "" && f.CommandUUID == t.inputID
	if lifecycle {
		t.queued = f.State == "queued"
	}
	replayed := f.Type == "user" && f.IsReplay && t.inputID != "" && f.UUID == t.inputID
	if replayed || lifecycle && f.State == "completed" {
		t.queued = false
		if t.owed == 1 {
			t.owed = 0
		}
	}
	switch f.Type {
	case "rate_limit_event":
		return false, t.out.Limits(parseLimits(f.Limits))
	case "stream_event":
		return false, t.stream(f.Event)
	case "assistant":
		return false, t.finished(f)
	case "user":
		return false, t.results(f)
	case "control_request":
		return false, t.request(f)
	case "control_cancel_request":
		_ = t.p.h.Unpin(f.RequestID)
		if cancel := t.asks[f.RequestID]; cancel != nil {
			cancel()
		}
	case "system":
		return false, t.system(f)
	case "result":
		if t.owed > 0 {
			t.owed--
			t.model = ""
			return false, nil
		}
		if t.stopped.Load() {
			return true, app.ErrTurnStopped
		}
		// On resume Claude Code can finish reporting an interrupted
		// background task while our input still waits in its queue.
		if t.queued && t.ctx.Err() == nil && f.Subtype == "success" && !f.IsError &&
			f.Turns != nil && *f.Turns == 0 {
			return false, nil
		}
		switch {
		case f.Subtype != "success":
			return true, fmt.Errorf("claude: turn failed (%s): %s", f.Subtype, truncate(failure(f), maxError))
		case f.IsError:
			return true, fmt.Errorf("claude: turn failed: %s", truncate(failure(f), maxError))
		}
		return true, nil
	}
	return false, nil
}

// failure is why a result says the turn failed.
func failure(f frame) string {
	if f.Result != "" {
		return f.Result
	}
	var errs []string
	if json.Unmarshal(f.Errors, &errs) == nil {
		return strings.Join(errs, "; ")
	}
	return string(f.Errors)
}

// system handles command changes and checks the reported permission mode.
func (t *turn) system(f frame) error {
	switch {
	case f.Subtype == "commands_changed":
		// The process decoded it before passing the frame on.
		return t.out.Commands(t.p.currentCommands())
	case f.Subtype == "init" && (t.caughtUp || t.owed > 0):
		// Checked by the Node that started the turn, or begun by Claude
		// Code in the mode it ran in then.
	case f.Subtype == "init":
		// The mode the turn started in stands even if a switch since has
		// been confirmed: this frame was written before it.
		if f.Mode != t.mode && !t.p.inMode(f.Mode) {
			// Something other than Vandra chose the mode, such as managed
			// settings; nothing may run under it.
			return fmt.Errorf("claude: running in permission mode %q, not %q", f.Mode, t.mode)
		}
		if f.Mode == t.mode {
			return t.out.Applied()
		}
	case f.Subtype == "api_retry":
		return t.retry(f)
	case f.Subtype == "status":
		if err := t.status(f); err != nil || f.Mode == "" {
			return err
		}
		if !t.p.reported(f.Mode) {
			return nil
		}
		if !offered(f.Mode) {
			return fmt.Errorf("claude: moved to permission mode %q", f.Mode)
		}
		return t.out.Moved(f.Mode)
	}
	return nil
}

func (t *turn) request(f frame) error {
	var req struct {
		Subtype string `json:"subtype"`
	}
	_ = json.Unmarshal(f.Request, &req)
	if t.answered[f.RequestID] {
		_ = t.p.h.Unpin(f.RequestID)
		return nil
	}
	if req.Subtype == "can_use_tool" {
		// Kept by the holder until answered, for a Node attaching after
		// the turn's output has outgrown it.
		if line, err := json.Marshal(map[string]any{"type": "control_request", "request_id": f.RequestID, "request": f.Request}); err == nil {
			_ = t.p.h.Pin(f.RequestID, append(line, '\n'))
		}
		t.ask(f.RequestID, f.Request)
		return nil
	}
	return t.p.send(map[string]any{
		"type":     "control_response",
		"response": map[string]any{"subtype": "error", "request_id": f.RequestID, "error": "unsupported request " + req.Subtype},
	})
}

func (t *turn) stream(raw json.RawMessage) error {
	var ev struct {
		Type    string `json:"type"`
		Index   int    `json:"index"`
		Message struct {
			ID string `json:"id"`
		} `json:"message"`
		Block block `json:"content_block"`
		Delta struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Thinking string `json:"thinking"`
		} `json:"delta"`
	}
	if json.Unmarshal(raw, &ev) != nil {
		return nil
	}
	switch ev.Type {
	case "message_start":
		t.msg, t.block = ev.Message.ID, nil
		if t.retrying {
			// The request went through.
			t.retrying = false
			return t.out.Live(app.Live{Replaces: retryID})
		}
	case "content_block_start":
		t.block = nil
		if (ev.Block.Type == "text" || ev.Block.Type == "thinking") && t.msg != "" {
			t.block = &partial{id: blockID(t.msg, ev.Index), reasoning: ev.Block.Type == "thinking"}
			t.block.add(ev.Block.Text + ev.Block.Thinking)
		}
	case "content_block_delta":
		switch {
		case t.block == nil:
		case ev.Delta.Type == "text_delta" && !t.block.reasoning:
			t.block.add(ev.Delta.Text)
		case ev.Delta.Type == "thinking_delta" && t.block.reasoning:
			t.block.add(ev.Delta.Thinking)
		}
	case "content_block_stop":
		return t.flush()
	}
	return nil
}

func (b *partial) add(text string) {
	if text == "" || b.text.Len() >= maxLiveText {
		return
	}
	b.text.WriteString(truncate(text, maxLiveText-b.text.Len()))
	b.dirty = true
}

func (t *turn) flush() error {
	b := t.block
	if b == nil || !b.dirty {
		return nil
	}
	b.dirty = false
	if b.reasoning {
		return t.out.Live(app.Live{Item: reasoning(b.id, b.text.String())})
	}
	return t.out.Live(app.Live{Item: agentText(b.id, b.text.String())})
}

// finished publishes each finished block of an assistant frame under its
// transcript id, replacing the block streamed so far.
func (t *turn) finished(f frame) error {
	var msg struct {
		ID      string  `json:"id"`
		Model   string  `json:"model"`
		Content []block `json:"content"`
	}
	if json.Unmarshal(f.Message, &msg) != nil || msg.ID == "" || f.UUID == "" {
		return nil
	}
	if msg.Model != "" && msg.Model != synthetic {
		t.model = msg.Model
	}
	first := t.frames[msg.ID]
	t.frames[msg.ID] += len(msg.Content)
	for j, c := range msg.Content {
		c.Text, c.Thinking = truncate(c.Text, maxLiveText), truncate(c.Thinking, maxLiveText)
		it := messageItem(itemID(f.UUID, j), msg.Model, c)
		if it == nil {
			continue
		}
		tmp := blockID(msg.ID, first+j)
		if t.block != nil && t.block.id == tmp {
			t.block = nil
		}
		if err := t.out.Live(app.Live{Item: it, Replaces: tmp}); err != nil {
			return err
		}
	}
	return nil
}

// results publishes the tool results Claude Code hands back to the model.
func (t *turn) results(f frame) error {
	var msg struct {
		Content []block `json:"content"`
	}
	if json.Unmarshal(f.Message, &msg) != nil || f.UUID == "" {
		return nil
	}
	for j, c := range msg.Content {
		if c.Type != "tool_result" {
			continue
		}
		if it := toolResult(itemID(f.UUID, j), c, nil); it != nil {
			if err := t.out.Live(app.Live{Item: it}); err != nil {
				return err
			}
		}
	}
	return nil
}

func agentText(id, text string) *apppb.Item {
	return &apppb.Item{Id: id, Kind: &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: text}}}
}

// itemID names the j-th block of the transcript entry uuid.
func itemID(uuid string, j int) string {
	if j == 0 {
		return uuid
	}
	return uuid + "/" + strconv.Itoa(j)
}

// truncate cuts s to at most n bytes without splitting a UTF-8 sequence.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && n < len(s) && s[n]&0xc0 == 0x80 {
		n--
	}
	return s[:n]
}
