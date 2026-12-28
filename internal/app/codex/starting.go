package codex

import (
	"context"
	"time"
)

// startBound bounds starting app-server and its handshake. Codex may first
// backfill its state DB from a long history, longer than any one caller
// waits; a caller giving up leaves the start to finish for the next, rather
// than killing a process still warming up and starting another.
const startBound = 2 * time.Minute

type starting struct {
	done   chan struct{}
	cancel context.CancelFunc
	rpc    *rpc
	err    error
}

// startConnecting starts connecting, as a.starting; a.mu is held.
func (a *Agent) startConnecting() *starting {
	ctx, cancel := context.WithTimeout(context.Background(), startBound)
	s := &starting{done: make(chan struct{}), cancel: cancel}
	a.starting = s
	connect := func(ctx context.Context) (*rpc, error) {
		switch {
		case a.dial != nil:
			return a.dialAndShake(ctx, a.dial)
		case a.EngineOnly:
			return a.startEngine(ctx)
		}
		return a.dialAndShake(ctx, a.dialLocal)
	}
	go func() {
		defer cancel()
		r, err := connect(ctx)
		a.mu.Lock()
		a.starting = nil
		if err == nil {
			a.rpc, a.loaded, a.loadedMCP = r, map[string]string{}, map[string]string{}
		}
		s.rpc, s.err = r, err
		a.mu.Unlock()
		close(s.done)
	}()
	return s
}

func (a *Agent) dialAndShake(ctx context.Context, dial func(context.Context) (wire, error)) (*rpc, error) {
	w, err := dial(ctx)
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
