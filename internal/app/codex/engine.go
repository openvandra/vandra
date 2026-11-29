package codex

import (
	"context"
	"errors"
	"time"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"github.com/Bowl42/vandra/internal/app/internal/bridgeconv"
)

const (
	// maxRuns bounds the Codex threads kept answering bridged
	// conversations; idle ones make room.
	maxRuns = 8
	// runIdle is how long a run waits for its conversation's next request,
	// parked tool calls included, before it is ended.
	runIdle = 15 * time.Minute
)

// Serve answers through this user's Codex sign-in, parking the requester's
// tool calls until the next bridged turn carries their results.
func (a *Agent) Serve(ctx context.Context, caller app.BridgeCaller, p *app.Provider, turn *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error {
	if len(turn.GetItems()) == 0 {
		return send(bridgeError(apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_INVALID, "no messages"))
	}
	who := caller.Session
	if who == "" {
		who = caller.Node
	}
	key := bridgeconv.RunKey(who, providerID(p), turn)
	settings := bridgeconv.Settings(turn)
	r, input, err := a.bridgeRuns().Claim(ctx, key, caller.Session, turn,
		func(r *run) bool { return r.settings == settings },
		func(ctx context.Context) (*run, bridgeconv.Input, error) {
			r, err := a.startRun(ctx, p, turn)
			if err != nil {
				return nil, bridgeconv.Input{}, err
			}
			r.settings = settings
			// The conversation so far as the thread's own history, where it
			// can be; else told in one message.
			if history, in, ok := r.conv.Seed(turn); ok {
				if err := r.seed(ctx, history); err != nil {
					r.close()
					return nil, bridgeconv.Input{}, err
				}
				return r, in, nil
			}
			in := r.conv.Start(turn)
			if err := bridgeconv.Fits(bridgeconv.Estimate(in), r.windows.Of(r.model)); err != nil {
				r.close()
				return nil, bridgeconv.Input{}, err
			}
			return r, in, nil
		})
	if err != nil {
		var refused *bridgeconv.Refusal
		if errors.As(err, &refused) {
			return send(bridgeError(refused.Kind, refused.Error()))
		}
		return err
	}
	ok := false
	defer func() { a.bridgeRuns().Release(key, r, ok) }()
	if err := r.give(ctx, input); err != nil {
		return err
	}
	emitted, stop, err := r.answer(ctx, send)
	if err != nil || stop == apppb.BridgeStopReason_BRIDGE_STOP_REASON_UNSPECIFIED {
		return err
	}
	r.conv.Served(turn, emitted, stop)
	ok = true
	return nil
}

// Release ends the runs answering session.
func (a *Agent) Release(_ context.Context, session string) error {
	a.bridgeRuns().CloseSession(session)
	return nil
}

func (a *Agent) bridgeRuns() *bridgeconv.Runs[*run] {
	a.runsOnce.Do(func() { a.runs = &bridgeconv.Runs[*run]{Max: maxRuns, Idle: runIdle} })
	return a.runs
}

func bridgeError(kind apppb.BridgeErrorKind, msg string) *apppb.BridgeEvent {
	return &apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Error{Error: &apppb.BridgeError{Kind: kind, Message: truncate(msg, 4096)}}}
}

// closeAllRuns ends every run, then the app-server they share.
func (a *Agent) closeAllRuns() {
	a.mu.Lock()
	if a.closing {
		done := a.engineClosed
		a.mu.Unlock()
		<-done
		return
	}
	a.closing = true
	a.engineClosed = make(chan struct{})
	a.mu.Unlock()
	a.bridgeRuns().CloseAll()
	a.engineMu.Lock()
	p := a.engine
	a.engine = nil
	a.engineMu.Unlock()
	if p != nil {
		p.close()
	}
	a.mu.Lock()
	a.closing = false
	close(a.engineClosed)
	a.mu.Unlock()
}
