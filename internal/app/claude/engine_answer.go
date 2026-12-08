package claude

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/bridge"
)

// maxCallArguments bounds the arguments of one call as they stream in.
const maxCallArguments = 4 << 20

// modelWait bounds waiting for the model to start answering a request.
// Claude Code retries a model it cannot reach for many minutes, a
// connection that is never answered for as long as the operating system
// waits on each of eleven attempts, and says nothing meanwhile: the
// requester's agent, told, tries again or says why.
var modelWait = 2 * time.Minute

// answer passes on what Claude Code answers until the model stops: for
// tool calls, which Claude Code then waits on, or for good. It returns the
// calls made and why it stopped; an unspecified stop is an answer that
// failed, already told.
func (r *run) answer(ctx context.Context, caller app.BridgeCaller, send func(*apppb.BridgeEvent) error) ([]string, apppb.BridgeStopReason, error) {
	a := answering{ctx: ctx, r: r, limits: caller.Limits, send: send, blocks: map[int]*callBlock{}}
	wait := time.NewTimer(modelWait)
	defer wait.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, 0, ctx.Err()
		case <-wait.C:
			if a.started {
				continue
			}
			return nil, 0, a.fail(apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_FAILED,
				"the model did not start answering within "+modelWait.String()+": Claude Code cannot reach it")
		case <-r.p.done:
			return nil, 0, a.fail(apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_FAILED, r.p.err.Error())
		case f := <-r.frames:
			stop, err := a.frame(f)
			// A failure told ends the answer: nothing more comes for it.
			if err != nil || stop != 0 || a.failed {
				return a.emitted, stop, err
			}
			if a.ended != 0 {
				a.finish(ctx)
				return a.emitted, a.ended, nil
			}
		}
	}
}

type answering struct {
	ctx     context.Context
	r       *run
	limits  func(context.Context, []*apppb.LimitWindow) error
	send    func(*apppb.BridgeEvent) error
	started bool
	named   bool
	blocks  map[int]*callBlock
	emitted []string
	usage   usage
	reason  string
	// ended is set once the model finished for good, Claude Code's turn
	// still to close.
	ended apppb.BridgeStopReason
	// reset is when a sign-in out of its limits may answer again.
	reset int64
	// model is the model answering, as it says.
	model string
	// failed is set once a failure was told.
	failed bool
}

// learn keeps the context window a result says the model answering has.
func (a *answering) learn(f frame) {
	if u, ok := f.ModelUsage[a.model]; ok && a.r.windows != nil {
		a.r.windows.Learn(a.r.model, u.ContextWindow)
	}
}

type usage struct{ Input, Output, CacheRead, CacheWrite int64 }

type callBlock struct {
	id, name string
	args     strings.Builder
	long     bool
}

type streamEvent struct {
	Type    string `json:"type"`
	Index   int    `json:"index"`
	Message struct {
		ID    string     `json:"id"`
		Model string     `json:"model"`
		Usage eventUsage `json:"usage"`
	} `json:"message"`
	Block struct {
		Type string `json:"type"`
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"content_block"`
	Delta struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		Thinking    string `json:"thinking"`
		Signature   string `json:"signature"`
		PartialJSON string `json:"partial_json"`
		StopReason  string `json:"stop_reason"`
	} `json:"delta"`
	Usage eventUsage `json:"usage"`
}

type eventUsage struct {
	Input       *int64 `json:"input_tokens"`
	Output      *int64 `json:"output_tokens"`
	CacheRead   *int64 `json:"cache_read_input_tokens"`
	CacheCreate *int64 `json:"cache_creation_input_tokens"`
}

func (a *answering) frame(f frame) (apppb.BridgeStopReason, error) {
	switch f.Type {
	case "stream_event":
		return a.event(f.Event)
	case "rate_limit_event":
		a.observe(f.Limits)
	case "result":
		if f.Turns != nil && *f.Turns == 0 && !f.IsError && f.Result == "" && !a.started {
			// Not this message's turn: resuming a record whose background
			// tasks never finished, Claude Code first closes one of its
			// own for their notices, without asking the model.
			return 0, nil
		}
		a.learn(f)
		if a.r.unclosed {
			a.r.unclosed = false
			return 0, nil
		}
		// A turn that ended without the model's stop. Not marked an error,
		// it is still one when the plan refused it or Claude Code said
		// why, as it does of a usage limit; else it was stopped.
		if !f.IsError && a.reset == 0 && f.Result == "" {
			return 0, a.fail(apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_FAILED, "Claude Code ended the answer")
		}
		kind := apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_FAILED
		msg := f.Result
		if msg == "" {
			msg = string(f.Errors)
		}
		if msg == "" {
			msg = "Claude Code ended the answer"
		}
		if tokens, window, ok := bridge.ParseTooLong(msg); ok {
			// The requester's agent compacts on this, as on its own API's.
			a.failed = true
			return 0, a.send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Error{Error: bridge.TooLong(tokens, window)}})
		}
		low := strings.ToLower(msg)
		switch {
		case a.reset != 0 || strings.Contains(low, "limit"):
			kind = apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_QUOTA
		case strings.Contains(low, "auth") || strings.Contains(low, "log in") || strings.Contains(low, "login"):
			kind = apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_AUTH
		case strings.Contains(low, "overloaded"):
			kind = apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_BUSY
		}
		return 0, a.fail(kind, msg)
	}
	return 0, nil
}

func (a *answering) fail(kind apppb.BridgeErrorKind, msg string) error {
	a.failed = true
	e := bridgeError(kind, truncate(msg, 4096))
	if kind == apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_QUOTA && a.reset != 0 {
		e.GetError().ResetMs = a.reset * 1000
	}
	return a.send(e)
}

func (a *answering) event(raw json.RawMessage) (apppb.BridgeStopReason, error) {
	var ev streamEvent
	if json.Unmarshal(raw, &ev) != nil {
		return 0, nil
	}
	if ev.Type != "message_start" && !a.started {
		// The end of an answer told before this request.
		return 0, nil
	}
	switch ev.Type {
	case "message_start":
		a.started, a.reason = true, ""
		a.r.said, a.r.lastBlock = ev.Message.ID, 0
		clear(a.blocks)
		a.usage.Input, a.usage.CacheRead, a.usage.CacheWrite = 0, 0, 0
		a.addUsage(ev.Message.Usage)
		if ev.Message.Model != "" {
			a.model = ev.Message.Model
		}
		if !a.named && ev.Message.Model != "" {
			a.named = true
			return 0, a.send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Model{Model: ev.Message.Model}})
		}
	case "content_block_start":
		a.r.lastBlock = max(a.r.lastBlock, ev.Index)
		if ev.Block.Type == "tool_use" {
			a.blocks[ev.Index] = &callBlock{id: ev.Block.ID, name: ev.Block.Name}
		}
	case "content_block_delta":
		switch ev.Delta.Type {
		case "text_delta":
			if ev.Delta.Text != "" {
				return 0, a.send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Text{Text: ev.Delta.Text}})
			}
		case "thinking_delta":
			if ev.Delta.Thinking != "" {
				return 0, a.send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Thinking{Thinking: &apppb.BridgeThinking{Text: ev.Delta.Thinking}}})
			}
		case "signature_delta":
			return 0, a.send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Thinking{Thinking: &apppb.BridgeThinking{Signature: ev.Delta.Signature}}})
		case "input_json_delta":
			if b := a.blocks[ev.Index]; b != nil && !b.long {
				if b.args.Len()+len(ev.Delta.PartialJSON) > maxCallArguments {
					b.long = true
				} else {
					b.args.WriteString(ev.Delta.PartialJSON)
				}
			}
		}
	case "content_block_stop":
		b := a.blocks[ev.Index]
		delete(a.blocks, ev.Index)
		// A tool not the requester's is Claude Code's own to refuse.
		name, ok := "", b != nil
		if ok {
			name, ok = a.r.tools[b.name]
		}
		if !ok {
			return 0, nil
		}
		args := b.args.String()
		if strings.TrimSpace(args) == "" || b.long {
			args = "{}"
		}
		a.emitted = append(a.emitted, b.id)
		return 0, a.send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Call{Call: &apppb.BridgeToolCall{
			Id: b.id, Name: name, Arguments: args,
		}}})
	case "message_delta":
		if ev.Delta.StopReason != "" {
			a.reason = ev.Delta.StopReason
		}
		a.addUsage(ev.Usage)
		u := a.usage
		var window int64
		if a.r.windows != nil {
			window = a.r.windows.Of(a.r.model)
		}
		return 0, a.send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Usage{Usage: &apppb.BridgeUsage{
			Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite, ContextWindow: window,
		}}})
	case "message_stop":
		a.started = false
		switch a.reason {
		case "tool_use":
			if len(a.emitted) == 0 {
				// Only calls of Claude Code's own: it answers them and asks
				// the model again.
				return 0, nil
			}
			return apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL, a.stop(apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL)
		case "max_tokens":
			a.ended = apppb.BridgeStopReason_BRIDGE_STOP_REASON_LENGTH
		case "refusal":
			a.ended = apppb.BridgeStopReason_BRIDGE_STOP_REASON_REFUSED
		default:
			a.ended = apppb.BridgeStopReason_BRIDGE_STOP_REASON_END
		}
		// Told at once, its record kept after: an answer whole is not
		// held behind giving the caller its record, which over a slow
		// link takes long enough for the link to fail.
		return 0, a.stop(a.ended)
	}
	return 0, nil
}

func (a *answering) addUsage(u eventUsage) {
	set := func(dst *int64, v *int64) {
		if v != nil {
			*dst = *v
		}
	}
	set(&a.usage.Input, u.Input)
	set(&a.usage.Output, u.Output)
	set(&a.usage.CacheRead, u.CacheRead)
	set(&a.usage.CacheWrite, u.CacheCreate)
}

// observe keeps what Claude Code says of its plan's limits: when a sign-in
// out of them may answer again, and its windows. Those are kept beside the
// answer, which a failure to keep them does not fail.
func (a *answering) observe(raw json.RawMessage) {
	var info limitInfo
	if json.Unmarshal(raw, &info) == nil && info.Status == "rejected" {
		a.reset = info.Reset
	}
	if a.limits == nil {
		return
	}
	if windows := parseLimits(raw); len(windows) > 0 {
		if err := a.limits(a.ctx, windows); err != nil {
			slog.Warn("bridge plan limits not kept", "agent", "claude", "error", err)
		}
	}
}

func (a *answering) stop(reason apppb.BridgeStopReason) error {
	return a.send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Stop{Stop: &apppb.BridgeStop{Reason: reason}}})
}

// finish waits for Claude Code to close a turn the model finished, so
// that the next message starts one of its own.
func (a *answering) finish(ctx context.Context) {
	t := time.NewTimer(endGrace)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.r.p.done:
			return
		case <-t.C:
			a.r.unclosed = true
			return
		case f := <-a.r.frames:
			switch f.Type {
			case "rate_limit_event":
				// Claude Code may say its plan's limits after the model stopped.
				a.observe(f.Limits)
			case "result":
				a.learn(f)
				return
			}
		}
	}
}
