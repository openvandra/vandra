package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

// interruptGrace bounds waiting for Codex to end an interrupted turn.
var interruptGrace = 10 * time.Second

// startTimeout bounds waiting for app-server to accept a turn.
var startTimeout = 30 * time.Second

const (
	// streamInterval coalesces streamed text: each update resends the whole
	// item.
	streamInterval = 40 * time.Millisecond
	maxError       = 500
)

func (a *Agent) Turn(ctx context.Context, s app.SessionRef, prompt app.Prompt, out app.Output) error {
	r, err := a.connect(ctx)
	if err != nil {
		return err
	}
	th, err := a.openThread(ctx, r, s, out, false)
	if err != nil {
		return err
	}
	abortUnbound := func() {
		if th.handoffFrom != "" {
			a.unloadQuietly(r, th.id)
		}
	}
	if err := a.settleForSession(ctx, r, s, th.id, th.provider, th.verifiedTurn); err != nil {
		abortUnbound()
		return err
	}
	active, startGen, ok := r.activeState(th.id)
	if !ok || active != "" {
		abortUnbound()
		return fmt.Errorf("%w: another client may have it open", errBusy)
	}
	// Subscribe first: the turn's first notifications may beat the reply
	// to turn/start.
	provider := ""
	if s.Provider != nil {
		provider = s.Provider.ID
	}
	sub, stop, ok := r.subscribeIfIdle(th.id, provider, startGen, false)
	if !ok {
		abortUnbound()
		return fmt.Errorf("%w: another client may have it open", errBusy)
	}
	defer stop()
	skills, err := reportSkills(ctx, r, s.Cwd, out)
	if err != nil {
		abortUnbound()
		return err
	}
	var started struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	// Not cut short by cancelling: once sent, the turn may have started,
	// and only its id lets it be interrupted.
	startCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), startTimeout)
	defer cancel()
	l := codexLevels[levelOf(s)]
	params := map[string]any{
		"threadId":       th.id,
		"input":          input(prompt, skills),
		"approvalPolicy": l.approval,
		"sandboxPolicy":  l.turn,
	}
	if s.Turn != "" {
		// Names the turn for a Node following it again.
		params["clientUserMessageId"] = s.Turn
	}
	model, effort := a.turnSettings(startCtx, r, s)
	if model != "" {
		params["model"] = model
	}
	if effort != "" {
		params["effort"] = effort
	}
	if err := ctx.Err(); err != nil {
		abortUnbound()
		return err
	}
	if cur, gen, ok := r.activeState(th.id); !ok || cur != "" || gen != startGen {
		abortUnbound()
		return fmt.Errorf("%w: another client may have it open", errBusy)
	}
	if err := bindThread(out, th); err != nil {
		abortUnbound()
		return err
	}
	out.Submitted()
	err = r.callIfIdle(startCtx, th.id, startGen, sub, "turn/start", params, &started)
	if err != nil {
		// Roll back a fresh handoff only when proven not sent (isUnsent) or
		// explicitly rejected via JSON-RPC error; ambiguous transport failures
		// keep the new binding so reattach can inspect it without replaying.
		if th.handoffFrom != "" && (isUnsent(err) || isRPCRejection(err)) {
			return a.rollbackAndUnload(r, out, th, err)
		}
		return err
	}
	a.noteOwnedTurn(s.ID, th.id, started.Turn.ID)
	if err := acknowledge(out, th.id, started.Turn.ID); err != nil {
		if started.Turn.ID != "" {
			interrupt(r, th.id, started.Turn.ID)
		}
		return err
	}
	// Codex takes the level with the turn; nothing has run yet.
	if err := out.Applied(); err != nil {
		interrupt(r, th.id, started.Turn.ID)
		return err
	}
	t := &turn{ctx: ctx, r: r, out: out, thread: th.id, id: started.Turn.ID, cwd: s.Cwd, spawned: a.noteChild,
		text: map[string]*partial{}, changes: map[string]json.RawMessage{}, asks: map[string]context.CancelFunc{}}
	defer t.stopAsks()
	t.skills = skills
	defer a.running(s.ID, t)()
	return t.follow(sub.ch)
}

// follow runs the turn to its end. Leaving early, it interrupts Codex,
// unless the Node is stopping for a while: then Codex carries on and the
// next Node follows the turn.
func (t *turn) follow(msgs <-chan message, pending ...message) error {
	ended, err := t.run(msgs, pending...)
	if !ended && !t.noInterrupt && !errors.Is(context.Cause(t.ctx), app.ErrDetached) {
		interrupt(t.r, t.thread, t.id)
	}
	return err
}

// run follows the turn until it ends, reporting whether Codex ended it.
func (t *turn) run(msgs <-chan message, pending ...message) (bool, error) {
	for _, m := range pending {
		if t.isRejected() {
			return false, fmt.Errorf("%w: another client may have it open", errBusy)
		}
		t.out.Alive()
		if done, err := t.handle(m); done || err != nil {
			return done, err
		}
	}
	tick := time.NewTicker(streamInterval)
	defer tick.Stop()
	cancelled := t.ctx.Done()
	var grace <-chan time.Time
	for {
		if t.isRejected() {
			return false, fmt.Errorf("%w: another client may have it open", errBusy)
		}
		select {
		case <-t.rejected:
			return false, fmt.Errorf("%w: another client may have it open", errBusy)
		case m, ok := <-msgs:
			if t.isRejected() {
				return false, fmt.Errorf("%w: another client may have it open", errBusy)
			}
			if !ok {
				return false, errors.New("codex: lost the thread's events")
			}
			t.out.Alive()
			// The turn's own outcome stands even after an interrupt was
			// asked for: Codex may finish the turn first.
			if done, err := t.handle(m); done || err != nil {
				return done, err
			}
		case <-tick.C:
			if err := t.flush(); err != nil {
				return false, err
			}
		case <-cancelled:
			if errors.Is(context.Cause(t.ctx), app.ErrDetached) {
				return false, context.Cause(t.ctx)
			}
			if t.noInterrupt {
				return false, t.ctx.Err()
			}
			cancelled, grace = nil, time.After(interruptGrace)
			interrupt(t.r, t.thread, t.id)
		case <-grace:
			return false, t.ctx.Err()
		case <-t.r.done:
			return false, t.r.closedErr()
		}
	}
}

func (t *turn) isRejected() bool {
	if t.rejected == nil {
		return false
	}
	select {
	case <-t.rejected:
		return true
	default:
		return false
	}
}

// turn maps one turn's events to live items and requests.
type turn struct {
	ctx         context.Context
	r           *rpc
	out         app.Output
	thread      string
	id          string
	cwd         string
	noInterrupt bool
	observeOnly bool
	rejected    <-chan struct{}
	// skills are those the turn's input named, for words given it later.
	skills []nativeSkill
	// text holds streamed text by item id until the item completes.
	text map[string]*partial
	// changes holds proposed file changes by item id, shown with their
	// approval request.
	changes map[string]json.RawMessage
	// asks cancels pending approvals by the server's request id.
	asks    map[string]context.CancelFunc
	askers  sync.WaitGroup
	callsMu sync.Mutex
	calls   map[string]*toolCall
	// stopped is set once the user denied a request and asked to stop.
	stopped atomic.Bool
	// spawned is told of each subagent the turn starts.
	spawned func(call, thread string)
	// running holds what commands print, by item id, until they complete.
	running map[string]*running
	// retries counts Codex's retries of its model; retryOver says the turn
	// went on since the last.
	retries   uint32
	retryOver bool
}

type partial struct {
	reasoning bool
	text      strings.Builder
	dirty     bool
}

type itemEvent struct {
	TurnID string          `json:"turnId"`
	ItemID string          `json:"itemId"`
	Delta  string          `json:"delta"`
	Item   json.RawMessage `json:"item"`
}

// handle processes one event and reports whether the turn has ended.
func (t *turn) handle(m message) (bool, error) {
	if t.observeOnly {
		return t.handleObserved(m)
	}
	if m.ID != nil {
		t.request(m)
		return false, nil
	}
	var ev itemEvent
	_ = json.Unmarshal(m.Params, &ev)
	switch m.Method {
	case "account/rateLimits/updated":
		return false, t.out.Limits(parseLimits(m.Params))
	case "skills/changed":
		_, err := reportSkills(t.ctx, t.r, t.cwd, t.out)
		return false, err
	case "item/started", "item/completed":
		if m.Method == "item/completed" {
			var it liveItem
			if json.Unmarshal(ev.Item, &it) == nil {
				if it.Type == "dynamicToolCall" {
					t.cancelCall(it.ID)
				}
				if ev.TurnID == t.id {
					delete(t.running, it.ID)
				}
			}
		}
		if ev.TurnID != t.id {
			return false, nil
		}
		if err := t.going(ev); err != nil {
			return false, err
		}
		return false, t.item(m.Method == "item/completed", ev.Item)
	case "item/agentMessage/delta":
		t.stream(ev, false)
		return false, t.going(ev)
	case "item/reasoning/summaryTextDelta", "item/reasoning/textDelta":
		t.stream(ev, true)
		return false, t.going(ev)
	case "item/commandExecution/outputDelta":
		t.printed(ev)
	case "error":
		return false, t.failed(m.Params)
	case "serverRequest/resolved":
		var p struct {
			RequestID json.RawMessage `json:"requestId"`
		}
		_ = json.Unmarshal(m.Params, &p)
		if cancel := t.asks[string(p.RequestID)]; cancel != nil {
			cancel() // answered elsewhere, or withdrawn
		}
	case "turn/plan/updated":
		var p struct {
			TurnID string     `json:"turnId"`
			Plan   []planStep `json:"plan"`
		}
		if json.Unmarshal(m.Params, &p) != nil || p.TurnID != t.id {
			return false, nil
		}
		return false, t.out.Live(app.Live{Item: planItem(livePlanID(p.TurnID), p.Plan)})
	case "turn/completed":
		return t.completed(m.Params)
	}
	return false, nil
}

// handleObserved follows a shared non-Vandra compaction in strict read-only
// observation mode: no Ask, Call, steer, cancel, or interrupt may run, and any
// server request or non-compaction/conflicting turn activity fails closed with
// errBusy.
func (t *turn) handleObserved(m message) (bool, error) {
	if m.ID != nil {
		_ = t.r.respondError(m.ID, "unexpected request during shared compaction")
		return false, fmt.Errorf("%w: another client may have it open", errBusy)
	}
	switch m.Method {
	case "item/started", "item/completed":
		var ev itemEvent
		if json.Unmarshal(m.Params, &ev) != nil || ev.TurnID != t.id {
			return false, fmt.Errorf("%w: another client may have it open", errBusy)
		}
		var it liveItem
		if json.Unmarshal(ev.Item, &it) != nil || it.Type != "contextCompaction" {
			return false, fmt.Errorf("%w: another client may have it open", errBusy)
		}
		if err := t.going(ev); err != nil {
			return false, err
		}
		return false, t.item(m.Method == "item/completed", ev.Item)
	case "turn/completed":
		var p struct {
			Turn struct {
				ID string `json:"id"`
			} `json:"turn"`
		}
		if json.Unmarshal(m.Params, &p) != nil || p.Turn.ID != t.id {
			return false, fmt.Errorf("%w: another client may have it open", errBusy)
		}
		return t.completed(m.Params)
	case "error":
		var ev struct {
			TurnID string `json:"turnId"`
		}
		if json.Unmarshal(m.Params, &ev) != nil || ev.TurnID != t.id {
			return false, fmt.Errorf("%w: another client may have it open", errBusy)
		}
		return false, t.failed(m.Params)
	case "turn/started", "turn/plan/updated":
		return false, fmt.Errorf("%w: another client may have it open", errBusy)
	case "thread/status/changed", "account/rateLimits/updated", "thread/tokenUsage/updated", "skills/changed":
		return false, nil
	default:
		if strings.HasPrefix(m.Method, "item/") || strings.HasPrefix(m.Method, "turn/") {
			return false, fmt.Errorf("%w: another client may have it open", errBusy)
		}
		return false, nil
	}
}

func (t *turn) item(completed bool, raw json.RawMessage) error {
	var it liveItem
	if json.Unmarshal(raw, &it) != nil {
		return nil
	}
	it.completed = completed
	if it.Type == "fileChange" {
		var fc struct {
			Changes json.RawMessage `json:"changes"`
		}
		_ = json.Unmarshal(raw, &fc)
		t.changes[it.ID] = fc.Changes
	}
	if completed {
		delete(t.text, it.ID)
		delete(t.changes, it.ID)
		if it.Type == "collabAgentToolCall" && collabTool(it.Tool) == spawnTool && len(it.Receivers) > 0 && t.spawned != nil {
			t.spawned(it.ID, it.Receivers[0])
		}
		if it.Type == "subAgentActivity" && it.Activity == "started" && t.spawned != nil {
			t.spawned(it.ID, it.AgentThread)
		}
	}
	for _, item := range it.items() {
		if err := t.out.Live(app.Live{Item: item}); err != nil {
			return err
		}
	}
	return nil
}

func (t *turn) stream(ev itemEvent, reasoning bool) {
	if ev.TurnID != t.id || ev.ItemID == "" {
		return
	}
	p := t.text[ev.ItemID]
	if p == nil {
		p = &partial{reasoning: reasoning}
		t.text[ev.ItemID] = p
	}
	if p.text.Len() < maxText {
		p.text.WriteString(truncate(ev.Delta, maxText-p.text.Len()))
		p.dirty = true
	}
}

func (t *turn) flush() error {
	if err := t.flushRunning(); err != nil {
		return err
	}
	for id, p := range t.text {
		if !p.dirty {
			continue
		}
		p.dirty = false
		item := agentItem(id, p.text.String())
		if p.reasoning {
			item = reasoningItem(id, []string{p.text.String()}, nil)
		}
		if err := t.out.Live(app.Live{Item: item}); err != nil {
			return err
		}
	}
	return nil
}

func (t *turn) completed(params json.RawMessage) (bool, error) {
	var p struct {
		Turn struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		} `json:"turn"`
	}
	_ = json.Unmarshal(params, &p)
	if p.Turn.ID != t.id {
		return false, nil
	}
	switch p.Turn.Status {
	case "completed":
		return true, nil
	case "interrupted":
		if err := t.ctx.Err(); err != nil {
			return true, err
		}
		if t.stopped.Load() {
			return true, nil // as the user asked
		}
		return true, errors.New("codex: turn interrupted")
	}
	msg := "unknown error"
	if p.Turn.Error != nil {
		msg = p.Turn.Error.Message
	}
	return true, fmt.Errorf("codex: turn %s: %s", p.Turn.Status, truncate(msg, maxError))
}
