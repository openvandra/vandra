package codex

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/Bowl42/vandra/internal/app"
)

var _ app.Compactor = (*Agent)(nil)

func (a *Agent) Compact(ctx context.Context, s app.SessionRef, out app.Output) error {
	r, err := a.connect(ctx)
	if err != nil {
		return err
	}
	thread, err := a.thread(ctx, r, s, out, false)
	if err != nil {
		return err
	}
	if err := settle(ctx, r, thread); err != nil {
		return err
	}
	// Subscribe first: notifications may beat the empty start reply.
	provider := ""
	if s.Provider != nil {
		provider = s.Provider.ID
	}
	msgs, stop := r.subscribe(thread, provider)
	defer stop()
	// Not cut short by cancelling: the started turn needs its id to be
	// interrupted, and only turn/started supplies it.
	startCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), startTimeout)
	defer cancel()
	out.Submitted()
	if err := r.call(startCtx, "thread/compact/start", map[string]any{"threadId": thread}, nil); err != nil {
		return err
	}
	id, pending, err := compactionStarted(startCtx, r, msgs)
	if err != nil {
		return err
	}
	if binder, ok := out.(app.NativeTurnBinder); ok {
		if err := binder.BindTurn(id); err != nil {
			if !errors.Is(context.Cause(ctx), app.ErrDetached) {
				interrupt(r, thread, id)
			}
			return err
		}
	}
	// No Applied: compaction does not take the session's permission level.
	t := &turn{ctx: ctx, r: r, out: out, thread: thread, id: id,
		text: map[string]*partial{}, changes: map[string]json.RawMessage{}, asks: map[string]context.CancelFunc{}}
	defer t.stopAsks()
	return t.follow(msgs, pending...)
}

// compactionStarted reads the id from the stream: the active turn may
// already have cleared by the time the start reply arrives.
func compactionStarted(ctx context.Context, r *rpc, msgs <-chan message) (string, []message, error) {
	var pending []message
	for {
		select {
		case m, ok := <-msgs:
			if !ok {
				return "", nil, errors.New("codex: lost the thread's events")
			}
			if m.Method == "turn/started" {
				var p struct {
					Turn struct {
						ID string `json:"id"`
					} `json:"turn"`
				}
				if json.Unmarshal(m.Params, &p) == nil && p.Turn.ID != "" {
					return p.Turn.ID, pending, nil
				}
			}
			if len(pending) == maxThreadBacklog {
				return "", nil, errors.New("codex: too many events before compaction started")
			}
			pending = append(pending, m)
		case <-ctx.Done():
			return "", nil, ctx.Err()
		case <-r.done:
			return "", nil, r.closedErr()
		}
	}
}
