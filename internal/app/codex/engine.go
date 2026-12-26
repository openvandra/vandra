package codex

import (
	"context"
	"errors"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/bridgeconv"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/bridge"
)

// maxRuns bounds the Codex threads kept answering bridged conversations;
// the least recently used makes room.
const maxRuns = 8

// Serve answers through this user's Codex sign-in, parking the requester's
// tool calls until the next bridged turn carries their results.
func (a *Agent) Serve(ctx context.Context, caller app.BridgeCaller, p *app.Provider, turn *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) (result error) {
	if a.EngineOnly {
		send = bridge.ExitEvents(send)
		defer bridge.ExitResult(ctx, &result)
	}
	if caller.GrantID != "" {
		caller.Node += "/" + caller.GrantID
	}
	if len(turn.GetItems()) == 0 {
		return send(bridgeError(apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_INVALID, "no messages"))
	}
	group := bridgeconv.Group(caller.Node, caller.Session, providerID(p), turn)
	settings := bridgeconv.Settings(turn)
	r, input, err := a.bridgeRuns().Claim(ctx, group, caller.Session, turn,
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
			return send(refused.Event())
		}
		return err
	}
	ok := false
	defer func() { a.bridgeRuns().Release(r, ok) }()
	if err := r.give(ctx, input); err != nil {
		return err
	}
	emitted, stop, err := r.answer(ctx, send, caller.Limits)
	if err != nil || stop == apppb.BridgeStopReason_BRIDGE_STOP_REASON_UNSPECIFIED {
		return err
	}
	r.conv.Served(turn, emitted, stop)
	ok = true
	return nil
}

// Release ends the runs answering session, all or those a stopped turn
// left, as ended says.
func (a *Agent) Release(_ context.Context, session string, ended bool) error {
	a.bridgeRuns().CloseSession(session, ended)
	return nil
}

func (a *Agent) bridgeRuns() *bridgeconv.Runs[*run] {
	a.runsOnce.Do(func() { a.runs = &bridgeconv.Runs[*run]{Max: maxRuns, Exit: a.EngineOnly} })
	return a.runs
}

func bridgeError(kind apppb.BridgeErrorKind, msg string) *apppb.BridgeEvent {
	return &apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Error{Error: &apppb.BridgeError{Kind: kind, Message: truncate(msg, 4096)}}}
}

// closeAllRuns ends every run and its isolated app-server.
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
	a.mu.Lock()
	a.closing = false
	close(a.engineClosed)
	a.mu.Unlock()
}
