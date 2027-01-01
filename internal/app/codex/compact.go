package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/openvandra/vandra/internal/app"
)

// Codex accepts explicit compaction and reports its own hard-limit
// compactions in the rollout. Its native ceiling cannot be disabled.
func (*Agent) SupportsIdleCompact() {}

func (a *Agent) Compact(ctx context.Context, s app.SessionRef, out app.Output) error {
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
	// Subscribe first: notifications may beat the empty start reply.
	provider := ""
	if s.Provider != nil {
		provider = s.Provider.ID
	}
	sub, stop, ok := r.subscribeIfIdle(th.id, provider, startGen, !th.exclusive)
	if !ok {
		abortUnbound()
		return fmt.Errorf("%w: another client may have it open", errBusy)
	}
	defer stop()
	// Not cut short by cancelling on exclusive threads: the started turn needs
	// its id to be interrupted, and only turn/started supplies it. Shared
	// non-Vandra threads are observe-only (never interrupted), so ctx
	// cancellation and router request rejection abort the wait immediately.
	baseCtx := context.WithoutCancel(ctx)
	if !th.exclusive {
		baseCtx = ctx
	}
	startCtx, cancel := context.WithTimeout(baseCtx, startTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		abortUnbound()
		return err
	}
	if err := checkCompactIdle(r, th.id, startGen, sub); err != nil {
		abortUnbound()
		return err
	}
	if err := bindThread(out, th); err != nil {
		abortUnbound()
		return err
	}
	if err := checkCompactIdle(r, th.id, startGen, sub); err != nil {
		if th.handoffFrom != "" {
			return a.rollbackAndUnload(r, out, th, err)
		}
		return err
	}
	out.Submitted()
	if err := r.callIfIdle(startCtx, th.id, startGen, sub, "thread/compact/start", map[string]any{"threadId": th.id}, nil); err != nil {
		if th.handoffFrom != "" && (isUnsent(err) || isRPCRejection(err)) {
			return a.rollbackAndUnload(r, out, th, err)
		}
		return err
	}
	id, pending, err := compactionStarted(startCtx, r, sub, startGen, th.exclusive)
	if err != nil {
		return err
	}
	// Only exclusive threads can prove ownership of the empty-reply compaction
	// turn; shared non-Vandra threads must never adopt, bind, or interrupt it.
	if th.exclusive {
		a.noteOwnedTurn(s.ID, th.id, id)
		if binder, ok := out.(app.NativeTurnBinder); ok {
			if err := binder.BindTurn(id); err != nil {
				if !errors.Is(context.Cause(ctx), app.ErrDetached) {
					interrupt(r, th.id, id)
				}
				return err
			}
		}
	}
	// No Applied: compaction does not take the session's permission level.
	t := &turn{ctx: ctx, r: r, out: out, thread: th.id, id: id, noInterrupt: !th.exclusive, observeOnly: !th.exclusive, rejected: sub.rejectedCh,
		text: map[string]*partial{}, changes: map[string]json.RawMessage{}, asks: map[string]context.CancelFunc{}}
	defer t.stopAsks()
	return t.follow(sub.ch, pending...)
}

// checkCompactIdle verifies no turn started on thread since startGen (and
// active tracking has not overflowed and no conflicting server request was
// rejected on sub) and drains any pre-call notifications from sub.ch before
// thread/compact/start is sent.
func checkCompactIdle(r *rpc, thread string, startGen uint64, sub *threadSub) error {
	if cur, gen, ok := r.activeState(thread); !ok || cur != "" || gen != startGen || r.subRejected(sub) {
		return fmt.Errorf("%w: another client may have it open", errBusy)
	}
	for {
		select {
		case m, ok := <-sub.ch:
			if !ok {
				if r.subRejected(sub) {
					return fmt.Errorf("%w: another client may have it open", errBusy)
				}
				return errors.New("codex: lost the thread's events")
			}
			if m.ID != nil {
				_ = r.respondError(m.ID, "unexpected request before compaction")
				return fmt.Errorf("%w: another client may have it open", errBusy)
			}
			if m.Method == "turn/started" {
				return fmt.Errorf("%w: another client may have it open", errBusy)
			}
		default:
			if cur, gen, ok := r.activeState(thread); !ok || cur != "" || gen != startGen || r.subRejected(sub) {
				return fmt.Errorf("%w: another client may have it open", errBusy)
			}
			return nil
		}
	}
}

// compactionStarted reads the id from the stream: the active turn may already
// have cleared by the time the start reply arrives. It accepts only a
// turn/started strictly after afterGen so pre-call external turns are never
// adopted or interrupted. On shared (non-exclusive) threads it additionally
// requires explicit contextCompaction item evidence matching the single started
// turn and fails closed with errBusy on any conflicting or non-compaction turn
// activity or router-rejected server request.
func compactionStarted(ctx context.Context, r *rpc, sub *threadSub, afterGen uint64, exclusive bool) (string, []message, error) {
	var pending []message
	var startedID, compactionTurn string
	appendPending := func(m message) error {
		if len(pending) == maxThreadBacklog {
			return errors.New("codex: too many events before compaction started")
		}
		pending = append(pending, m)
		return nil
	}
	for {
		if !exclusive && r.subRejected(sub) {
			return "", nil, fmt.Errorf("%w: another client may have it open", errBusy)
		}
		select {
		case <-sub.rejectedCh:
			return "", nil, fmt.Errorf("%w: another client may have it open", errBusy)
		case m, ok := <-sub.ch:
			if !exclusive && r.subRejected(sub) {
				return "", nil, fmt.Errorf("%w: another client may have it open", errBusy)
			}
			if !ok {
				return "", nil, errors.New("codex: lost the thread's events")
			}
			if exclusive {
				if m.Method == "turn/started" {
					if m.gen <= afterGen {
						return "", nil, fmt.Errorf("%w: another client may have it open", errBusy)
					}
					var p struct {
						Turn struct {
							ID string `json:"id"`
						} `json:"turn"`
					}
					if json.Unmarshal(m.Params, &p) == nil && p.Turn.ID != "" {
						return p.Turn.ID, pending, nil
					}
				}
				if err := appendPending(m); err != nil {
					return "", nil, err
				}
				continue
			}

			if m.ID != nil {
				_ = r.respondError(m.ID, "unexpected request during shared compaction")
				return "", nil, fmt.Errorf("%w: another client may have it open", errBusy)
			}
			switch m.Method {
			case "turn/started":
				if m.gen <= afterGen || startedID != "" {
					return "", nil, fmt.Errorf("%w: another client may have it open", errBusy)
				}
				var p struct {
					Turn struct {
						ID string `json:"id"`
					} `json:"turn"`
				}
				if json.Unmarshal(m.Params, &p) != nil || p.Turn.ID == "" {
					return "", nil, fmt.Errorf("%w: another client may have it open", errBusy)
				}
				if compactionTurn != "" {
					if compactionTurn != p.Turn.ID {
						return "", nil, fmt.Errorf("%w: another client may have it open", errBusy)
					}
					return p.Turn.ID, pending, nil
				}
				startedID = p.Turn.ID
			case "item/started", "item/completed":
				var ev struct {
					TurnID string `json:"turnId"`
					Item   struct {
						Type string `json:"type"`
					} `json:"item"`
				}
				if json.Unmarshal(m.Params, &ev) != nil || ev.TurnID == "" || ev.Item.Type != "contextCompaction" {
					return "", nil, fmt.Errorf("%w: another client may have it open", errBusy)
				}
				if compactionTurn != "" && compactionTurn != ev.TurnID {
					return "", nil, fmt.Errorf("%w: another client may have it open", errBusy)
				}
				if err := appendPending(m); err != nil {
					return "", nil, err
				}
				if startedID != "" {
					if startedID != ev.TurnID {
						return "", nil, fmt.Errorf("%w: another client may have it open", errBusy)
					}
					return startedID, pending, nil
				}
				compactionTurn = ev.TurnID
			case "turn/completed", "turn/plan/updated":
				return "", nil, fmt.Errorf("%w: another client may have it open", errBusy)
			case "error":
				var ev struct {
					TurnID string `json:"turnId"`
				}
				if json.Unmarshal(m.Params, &ev) != nil || ev.TurnID == "" ||
					(startedID == "" && compactionTurn == "") ||
					(startedID != "" && ev.TurnID != startedID) ||
					(compactionTurn != "" && ev.TurnID != compactionTurn) {
					return "", nil, fmt.Errorf("%w: another client may have it open", errBusy)
				}
				if err := appendPending(m); err != nil {
					return "", nil, err
				}
			default:
				if strings.HasPrefix(m.Method, "item/") || strings.HasPrefix(m.Method, "turn/") {
					return "", nil, fmt.Errorf("%w: another client may have it open", errBusy)
				}
				if err := appendPending(m); err != nil {
					return "", nil, err
				}
			}
		case <-ctx.Done():
			return "", nil, context.Cause(ctx)
		case <-r.done:
			return "", nil, r.closedErr()
		}
	}
}
