package codex

import (
	"context"
	"time"
)

// warmBound bounds warming the engine's state DB: Codex's lease on a
// backfill it is running. A Codex killed while it backfills leaves its
// lease for that long, and every start meanwhile waits 30 s for it, then
// runs without the DB; so the warming is never cut short sooner.
const warmBound = 15 * time.Minute

// warming is the start that fills EngineState's state DB.
type warming struct {
	done   chan struct{}
	cancel context.CancelFunc
	err    error
}

// startEngine starts an engine process and shakes hands with it, once
// the state DB is warm.
func (a *Agent) startEngine(ctx context.Context) (*rpc, error) {
	if err := a.warm(ctx); err != nil {
		return nil, err
	}
	w, err := a.startEngineProcess()
	if err != nil {
		return nil, err
	}
	r := newRPC(w)
	if err := handshake(ctx, r); err != nil {
		r.close()
		return nil, err
	}
	return r, nil
}

// warm waits, until ctx ends, for one engine process of the agent's
// lifetime to have started: on a new EngineState it fills the state DB
// from the home's rollouts before it answers. A caller giving up leaves
// it to finish, alone, rather than killing a backfill.
func (a *Agent) warm(ctx context.Context) error {
	a.mu.Lock()
	if a.warmed {
		a.mu.Unlock()
		return nil
	}
	w := a.warming
	if w == nil {
		wctx, cancel := context.WithTimeout(context.Background(), warmBound)
		w = &warming{done: make(chan struct{}), cancel: cancel}
		a.warming = w
		go a.warmUp(wctx, w)
	}
	a.mu.Unlock()
	select {
	case <-w.done:
		return w.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (a *Agent) warmUp(ctx context.Context, w *warming) {
	defer w.cancel()
	p, err := a.startEngineProcess()
	if err == nil {
		r := newRPC(p)
		err = handshake(ctx, r)
		r.close()
	}
	a.mu.Lock()
	a.warming = nil
	a.warmed = err == nil
	w.err = err
	a.mu.Unlock()
	close(w.done)
}

// stopWarming ends a warming under way, as the agent closes.
func (a *Agent) stopWarming() {
	a.mu.Lock()
	w := a.warming
	a.mu.Unlock()
	if w != nil {
		w.cancel()
		<-w.done
	}
}
