package app

import "context"

type exitCall struct{ cancel context.CancelFunc }

// A single bounded set covers discovery and borrowed turns, including dials
// already in progress when participation changes.
func (a *App) beginExitCall(ctx context.Context) (context.Context, func(), error) {
	a.exitMu.Lock()
	defer a.exitMu.Unlock()
	if a.exitOff.Load() {
		return nil, nil, exitUnavailable()
	}
	if len(a.exitCalls) >= 128 {
		return nil, nil, busy()
	}
	ctx, cancel := context.WithCancel(ctx)
	call := &exitCall{cancel}
	if a.exitCalls == nil {
		a.exitCalls = make(map[*exitCall]struct{})
	}
	a.exitCalls[call] = struct{}{}
	return ctx, func() {
		cancel()
		a.exitMu.Lock()
		delete(a.exitCalls, call)
		a.exitMu.Unlock()
	}, nil
}
