package claude

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"hash"
	"log/slog"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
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
// failed, already told, and settled says Claude Code ended its turn on it,
// ready for the next message.
func (r *run) answer(ctx context.Context, caller app.BridgeCaller, send func(*apppb.BridgeEvent) error) (emitted []string, stop apppb.BridgeStopReason, settled bool, err error) {
	a := answering{ctx: ctx, r: r, limits: caller.Limits, send: send, blocks: map[int]*callBlock{}}
	wait := time.NewTimer(modelWait)
	defer wait.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, 0, false, ctx.Err()
		case <-wait.C:
			if a.started {
				continue
			}
			if a.ended != 0 {
				return nil, 0, false, a.fail(apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_FAILED, "Claude Code did not close the answer within "+modelWait.String(),
					bridge.Cause{Class: bridge.CauseAnswerClose, Waited: modelWait})
			}
			return nil, 0, false, a.fail(apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_FAILED,
				"the model did not start answering within "+modelWait.String()+": Claude Code cannot reach it",
				bridge.Cause{Class: bridge.CauseModelStart, Waited: modelWait})
		case <-r.p.done:
			return nil, 0, false, a.fail(apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_FAILED, r.p.err.Error(), bridge.ExitCause(r.p.err))
		case f := <-r.frames:
			stop, err := a.frame(f)
			// A failure told ends the answer: nothing more comes for it.
			if err != nil || stop != 0 || a.failed {
				return a.emitted, stop, a.settled && !a.shown, err
			}
			if a.ended != 0 {
				wait.Reset(modelWait)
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
	// ended is the model's proposed final stop, awaiting the SDK result.
	ended apppb.BridgeStopReason
	// reset is when a sign-in out of its limits may answer again.
	reset int64
	// model is the model answering, as it says.
	model string
	// failed is set once a failure was told, settled where Claude Code
	// ended its turn on it, the conversation still its own to go on.
	failed, settled bool
	// shown is set once text or a call reached the requester: a failed
	// answer that showed some is not retried as one that showed none.
	shown bool
	// Retry reasoning can be merged by the caller into one thinking block.
	// Keep only its length and hash, plus the native synthetic user messages.
	visible             bool
	retryHash           hash.Hash
	retryBytes          int
	retryMessages       []json.RawMessage
	retrySignatureHash  hash.Hash
	retrySignatureBytes int
}

// learn keeps the context window a result says the model answering has.
func (a *answering) learn(f frame) {
	if a.r.windows != nil {
		a.r.windows.Learn(a.r.model, f.resultWindow(a.r.p, a.model))
	}
}

type usage struct {
	Input, Output, CacheRead, CacheWrite int64
	// CacheWrite5m and CacheWrite1h split CacheWrite by lifetime, where
	// split says the model said so and their sum is CacheWrite.
	CacheWrite5m, CacheWrite1h int64
	split                      bool
}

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
	// CacheCreation splits CacheCreate by lifetime.
	CacheCreation *struct {
		Minutes *int64 `json:"ephemeral_5m_input_tokens"`
		Hour    *int64 `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
}

func (a *answering) frame(f frame) (apppb.BridgeStopReason, error) {
	switch f.Type {
	case "assistant":
		if f.Parent == nil {
			a.r.assistantUUID = f.UUID
		}
	case "user":
		if f.Synthetic && f.Parent == nil && a.ended == apppb.BridgeStopReason_BRIDGE_STOP_REASON_END && !a.visible && a.retryBytes > 0 && retryMessage(f.Message) && len(a.retryMessages) < 2 {
			a.retryMessages = append(a.retryMessages, f.Message)
		}
	case "stream_event":
		return a.event(f.Event)
	case "rate_limit_event":
		a.observe(f.Limits)
	case "result":
		if f.Turns != nil && *f.Turns == 0 && !f.IsError && f.Result == "" && !a.started {
			// Not this message's turn: resuming a transcript whose background
			// tasks never finished, Claude Code first closes one of its
			// own for their notices, without asking the model.
			return 0, nil
		}
		if a.ended != 0 && !f.IsError {
			if a.model != "" {
				a.learn(f)
			}
			return a.ended, a.stop(a.ended)
		}
		// A turn that ended without the model's stop. Not marked an error,
		// it is still one when the plan refused it or Claude Code said
		// why, as it does of a usage limit; else it was stopped.
		if !f.IsError && a.reset == 0 && f.Result == "" {
			a.settled = true
			return 0, a.fail(apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_FAILED, "Claude Code ended the answer", bridge.Cause{Class: bridge.CauseEngineEnded})
		}
		kind := apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_FAILED
		msg := f.Result
		if msg == "" {
			msg = string(f.Errors)
		}
		cause := bridge.ParseCause(msg)
		if msg == "" {
			msg = "Claude Code ended the answer"
			cause.Class = bridge.CauseEngineEnded
		}
		if tokens, window, ok := bridge.ParseTooLong(msg); ok {
			// The requester's agent compacts on this, as on its own API's.
			a.failed = true
			a.r.failure = cause
			return 0, a.send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Error{Error: bridge.TooLong(tokens, window)}})
		}
		a.settled = true
		switch {
		case a.reset != 0 || cause.Class == bridge.CauseUsageLimit:
			kind = apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_QUOTA
			cause.Class = bridge.CauseUsageLimit
		case cause.Class == bridge.CauseInvalidRequest:
			kind = apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_INVALID
		case cause.Class == bridge.CauseAuth:
			kind = apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_AUTH
		case cause.Class == bridge.CauseOverloaded:
			kind = apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_BUSY
		}
		return 0, a.fail(kind, msg, cause)
	}
	return 0, nil
}

// fail tells the requester the answer failed, and keeps its cause for the
// log.
func (a *answering) fail(kind apppb.BridgeErrorKind, msg string, cause bridge.Cause) error {
	a.failed = true
	a.r.failure = cause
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
		if a.ended == apppb.BridgeStopReason_BRIDGE_STOP_REASON_END && !a.visible && a.retryBytes > 0 && a.retryBytes <= 16<<20 && len(a.retryMessages) != 0 && a.r.retryOwner != nil && a.r.retryKey != "" {
			point := retryPoint{Anchor: a.r.retryAnchor, Bytes: a.retryBytes, Thinking: hex.EncodeToString(a.retryHash.Sum(nil)), Messages: a.retryMessages}
			if a.retrySignatureHash != nil {
				point.SignatureBytes, point.Signature = a.retrySignatureBytes, hex.EncodeToString(a.retrySignatureHash.Sum(nil))
			}
			if err := a.r.retryOwner.saveRetryPoint(a.r.retryKey, point); err != nil {
				slog.Warn("bridge retry replay not retained", "agent", "claude")
			}
		}
		// A thinking-only end_turn may be retried by Claude Code before
		// its SDK turn ends. Keep reading; only its result confirms a final.
		a.started, a.reason, a.ended = true, "", 0
		a.visible = false
		clear(a.blocks)
		a.usage.Input, a.usage.CacheRead, a.usage.CacheWrite = 0, 0, 0
		a.usage.CacheWrite5m, a.usage.CacheWrite1h, a.usage.split = 0, 0, false
		a.addUsage(ev.Message.Usage)
		if ev.Message.Model != "" {
			a.model = ev.Message.Model
		}
		if !a.named && ev.Message.Model != "" {
			a.named = true
			return 0, a.send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Model{Model: ev.Message.Model}})
		}
	case "content_block_start":
		if ev.Block.Type == "tool_use" {
			a.visible = true
			a.blocks[ev.Index] = &callBlock{id: ev.Block.ID, name: ev.Block.Name}
		}
	case "content_block_delta":
		switch ev.Delta.Type {
		case "text_delta":
			if ev.Delta.Text != "" {
				a.visible, a.shown = true, true
				return 0, a.send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Text{Text: ev.Delta.Text}})
			}
		case "thinking_delta":
			if ev.Delta.Thinking != "" {
				if a.retryHash == nil {
					a.retryHash = sha256.New()
				}
				a.retryHash.Write([]byte(ev.Delta.Thinking))
				a.retryBytes += len(ev.Delta.Thinking)
				return 0, a.send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Thinking{Thinking: &apppb.BridgeThinking{Text: ev.Delta.Thinking}}})
			}
		case "signature_delta":
			if a.retrySignatureHash == nil {
				a.retrySignatureHash = sha256.New()
			}
			a.retrySignatureHash.Write([]byte(ev.Delta.Signature))
			a.retrySignatureBytes += len(ev.Delta.Signature)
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
		a.emitted, a.shown = append(a.emitted, b.id), true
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
		return 0, a.send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Usage{Usage: u.bridgeUsage(window)}})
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
		return 0, nil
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
	if c := u.CacheCreation; c != nil && (c.Minutes != nil || c.Hour != nil) {
		a.usage.CacheWrite5m, a.usage.CacheWrite1h = 0, 0
		set(&a.usage.CacheWrite5m, c.Minutes)
		set(&a.usage.CacheWrite1h, c.Hour)
	}
	a.usage.split = u.CacheCreation != nil || a.usage.split
}

// bridgeUsage is u as the requester is told it: the split of its cache
// writes only where it accounts for them all.
func (u usage) bridgeUsage(window int64) *apppb.BridgeUsage {
	out := &apppb.BridgeUsage{Input: u.Input, Output: u.Output, CacheRead: u.CacheRead, CacheWrite: u.CacheWrite, ContextWindow: window}
	if u.split && u.CacheWrite5m >= 0 && u.CacheWrite1h >= 0 && u.CacheWrite5m+u.CacheWrite1h == u.CacheWrite {
		out.CacheWrite_5M, out.CacheWrite_1H = &u.CacheWrite5m, &u.CacheWrite1h
	}
	return out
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
	// An event whose windows were all dropped still says one arrived.
	if err := a.limits(a.ctx, parseLimits(raw)); err != nil {
		slog.Warn("bridge plan limits not kept", "agent", "claude")
	}
}

func (a *answering) stop(reason apppb.BridgeStopReason) error {
	return a.send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Stop{Stop: &apppb.BridgeStop{Reason: reason}}})
}
