package codex

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
)

const maxCallArguments = 4 << 20

// answer stops at a model response containing direct calls, or when the code
// runner invokes a dynamic tool. The next Serve resumes the same Codex turn.
func (r *run) answer(ctx context.Context, send func(*apppb.BridgeEvent) error, limits func(context.Context, []*apppb.LimitWindow) error) ([]string, apppb.BridgeStopReason, error) {
	a := answering{r: r, send: send, limits: limits, streamed: map[string]bool{}}
	if err := send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Model{Model: r.model}}); err != nil {
		return nil, 0, err
	}
	for {
		select {
		case <-ctx.Done():
			return nil, 0, ctx.Err()
		case <-r.ctx.Done():
			return nil, 0, a.fail(ctx, engineFailure{Message: "Codex run closed"})
		case <-r.p.done:
			return nil, 0, a.fail(ctx, engineFailure{Message: r.p.closedErr().Error()})
		case m, ok := <-r.msgs:
			if !ok {
				return nil, 0, a.fail(ctx, engineFailure{Message: "Codex thread's events closed"})
			}
			done, stop, err := a.message(ctx, m)
			if done || err != nil {
				return a.emitted, stop, err
			}
		}
	}
}

type answering struct {
	r       *run
	send    func(*apppb.BridgeEvent) error
	limits  func(context.Context, []*apppb.LimitWindow) error
	emitted []string
	// streamed are the messages whose text came in deltas; any other's
	// comes whole as it completes.
	streamed map[string]bool
}

type engineFailure struct {
	Message string          `json:"message"`
	Info    json.RawMessage `json:"codexErrorInfo"`
}

type engineEvent struct {
	ThreadID  string          `json:"threadId"`
	TurnID    string          `json:"turnId"`
	Delta     string          `json:"delta"`
	ItemID    string          `json:"itemId"`
	CallID    string          `json:"callId"`
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
	Namespace json.RawMessage `json:"namespace"`
	Item      struct {
		Type      string `json:"type"`
		ID        string `json:"id"`
		Text      string `json:"text"`
		CallID    string `json:"call_id"`
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"item"`
	Usage struct {
		Input      int64  `json:"inputTokens"`
		Cached     int64  `json:"cachedInputTokens"`
		CacheWrite int64  `json:"cacheWriteInputTokens"`
		Output     int64  `json:"outputTokens"`
		Reasoning  *int64 `json:"reasoningOutputTokens"`
	} `json:"usage"`
	Turn struct {
		ID     string         `json:"id"`
		Status string         `json:"status"`
		Error  *engineFailure `json:"error"`
	} `json:"turn"`
	Error      engineFailure `json:"error"`
	WillRetry  bool          `json:"willRetry"`
	TokenUsage struct {
		Window int64 `json:"modelContextWindow"`
	} `json:"tokenUsage"`
}

func (a *answering) message(ctx context.Context, m message) (bool, apppb.BridgeStopReason, error) {
	// Account notifications have no thread ID. The RPC router attributes them.
	if m.ID == nil && m.Method == "account/rateLimits/updated" {
		if a.limits != nil {
			// A failed observation must not fail the answer. An event whose
			// windows were all dropped still says one arrived.
			_ = a.limits(ctx, parseLimits(m.Params))
		}
		return false, 0, nil
	}
	var p engineEvent
	if json.Unmarshal(m.Params, &p) != nil || p.ThreadID != a.r.thread || p.TurnID != "" && p.TurnID != a.r.turn {
		return false, 0, nil
	}
	if m.ID != nil {
		if m.Method == "item/tool/call" {
			// Code-mode calls arrive from the runner, without a model-level
			// function_call item to announce them first.
			name, known := a.r.tools[p.Tool]
			if isNull(p.Namespace) && known && p.CallID != "" && a.r.pending[p.CallID] == "" {
				if len(a.emitted) >= maxToolCalls || len(p.Arguments) > maxCallArguments || !json.Valid(p.Arguments) {
					_ = a.r.p.respond(m.ID, toolReply("Error: invalid tool call", false))
					return true, 0, a.fail(ctx, engineFailure{Message: "Codex returned an invalid tool call"})
				}
				a.r.pending[p.CallID] = p.Tool
				a.emitted = append(a.emitted, p.CallID)
				if !a.r.parkCall(m, p) {
					return true, 0, a.fail(ctx, engineFailure{Message: "Codex tool call could not be parked"})
				}
				if err := a.send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Call{Call: &apppb.BridgeToolCall{Id: p.CallID, Name: name, Arguments: string(p.Arguments)}}}); err != nil {
					return true, 0, err
				}
				return true, apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL, a.stop(apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL)
			}
			a.r.parkCall(m, p)
		} else {
			_ = a.r.p.respondError(m.ID, "a bridged turn asks nobody")
		}
		return false, 0, nil
	}
	switch m.Method {
	case "item/agentMessage/delta":
		a.streamed[p.ItemID] = true
		return false, 0, a.send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Text{Text: p.Delta}})
	case "item/completed":
		if p.Item.Type == "agentMessage" && !a.streamed[p.Item.ID] && p.Item.Text != "" {
			return false, 0, a.send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Text{Text: p.Item.Text}})
		}
	case "item/reasoning/summaryTextDelta", "item/reasoning/textDelta":
		return false, 0, a.send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Thinking{Thinking: &apppb.BridgeThinking{Text: p.Delta}}})
	case "rawResponseItem/completed":
		it := p.Item
		name, known := a.r.tools[it.Name]
		if it.Type != "function_call" || !known {
			return false, 0, nil
		}
		if len(a.emitted) >= maxToolCalls || it.CallID == "" {
			return true, 0, a.fail(ctx, engineFailure{Message: "Codex returned too many tool calls or no call id"})
		}
		if _, duplicate := a.r.pending[it.CallID]; duplicate {
			return false, 0, nil
		}
		args := it.Arguments
		if strings.TrimSpace(args) == "" || len(args) > maxCallArguments {
			args = "{}"
		}
		a.r.pending[it.CallID] = it.Name
		a.emitted = append(a.emitted, it.CallID)
		return false, 0, a.send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Call{Call: &apppb.BridgeToolCall{Id: it.CallID, Name: name, Arguments: args}}})
	case "rawResponse/completed":
		u := p.Usage
		if err := a.send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Usage{Usage: &apppb.BridgeUsage{
			Input: max(0, u.Input-u.Cached), CacheRead: u.Cached, CacheWrite: u.CacheWrite, Output: u.Output, Reasoning: u.Reasoning,
			ContextWindow: a.r.windows.Of(a.r.model),
		}}}); err != nil {
			return true, 0, err
		}
		if len(a.emitted) != 0 {
			return true, apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL, a.stop(apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL)
		}
	case "thread/tokenUsage/updated":
		a.r.windows.Learn(a.r.model, p.TokenUsage.Window)
	case "error":
		if !p.WillRetry {
			return true, 0, a.fail(ctx, p.Error)
		}
	case "turn/completed":
		if p.Turn.ID != a.r.turn {
			return false, 0, nil
		}
		a.r.turn = ""
		if p.Turn.Status == "completed" {
			return true, apppb.BridgeStopReason_BRIDGE_STOP_REASON_END, a.stop(apppb.BridgeStopReason_BRIDGE_STOP_REASON_END)
		}
		if p.Turn.Error != nil {
			return true, 0, a.fail(ctx, *p.Turn.Error)
		}
		return true, 0, a.fail(ctx, engineFailure{Message: "Codex turn " + p.Turn.Status})
	}
	return false, 0, nil
}

func (a *answering) stop(reason apppb.BridgeStopReason) error {
	return a.send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Stop{Stop: &apppb.BridgeStop{Reason: reason}}})
}

func (r *run) parkCall(m message, p engineEvent) bool {
	_, known := r.tools[p.Tool]
	if !isNull(p.Namespace) || !known || p.CallID == "" || r.pending[p.CallID] != p.Tool {
		_ = r.p.respond(m.ID, toolReply("Error: no tool "+p.Tool, false))
		return false
	}
	r.mu.Lock()
	if r.closed || r.waiting >= maxToolCalls {
		r.mu.Unlock()
		_ = r.p.respond(m.ID, toolReply("Error: too many tool calls or run closed", false))
		return false
	}
	delete(r.pending, p.CallID)
	r.waiting++
	r.waiters.Add(1)
	r.mu.Unlock()
	go func() {
		defer r.waiters.Done()
		defer func() { r.mu.Lock(); r.waiting--; r.mu.Unlock() }()
		a, err := r.parking.Wait(r.ctx, p.CallID)
		if err != nil {
			return
		}
		_ = r.p.send(r.ctx, map[string]any{"id": m.ID, "result": toolReply(a.Text, !a.Failed, a.Images...)})
	}()
	return true
}

func (a *answering) fail(ctx context.Context, failure engineFailure) error {
	var info string
	if json.Unmarshal(failure.Info, &info) != nil {
		var variant map[string]json.RawMessage
		_ = json.Unmarshal(failure.Info, &variant)
		for key := range variant {
			info = key
		}
	}
	kind := apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_FAILED
	switch info {
	case "usageLimitExceeded", "rateLimitExceeded":
		kind = apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_QUOTA
	case "unauthorized":
		kind = apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_AUTH
	case "serverOverloaded":
		kind = apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_BUSY
	case "contextWindowExceeded", "badRequest":
		kind = apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_INVALID
	}
	e := bridgeError(kind, failure.Message)
	if tokens, window, long := bridge.ParseTooLong(failure.Message); info == "contextWindowExceeded" || long {
		e = &apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Error{Error: bridge.TooLong(tokens, window)}}
	}
	if kind == apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_QUOTA {
		e.GetError().ResetMs = a.r.quotaReset(ctx)
	}
	return a.send(e)
}

func (r *run) quotaReset(ctx context.Context) int64 {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	var got struct {
		Limits rateLimitSnapshot            `json:"rateLimits"`
		ByID   map[string]rateLimitSnapshot `json:"rateLimitsByLimitId"`
	}
	if r.p.call(ctx, "account/rateLimits/read", map[string]any{}, &got) != nil {
		return 0
	}
	var reset int64
	latest := func(l rateLimitSnapshot) {
		for _, w := range []*rateLimitWindow{l.Primary, l.Secondary} {
			if w != nil && w.Used != nil && *w.Used >= 100 && w.Reset > reset && w.Reset <= math.MaxInt64/1000 {
				reset = w.Reset
			}
		}
	}
	latest(got.Limits)
	for _, l := range got.ByID {
		latest(l)
	}
	return reset * 1000
}
