package app

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// eventsChanged tells readers waiting for events that the log moved on.
type eventsChanged struct {
	mu sync.Mutex
	ch chan struct{}
}

// changed is closed the next time the log moves on.
func (c *eventsChanged) changed() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ch == nil {
		c.ch = make(chan struct{})
	}
	return c.ch
}

func (c *eventsChanged) tell() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.ch != nil {
		close(c.ch)
		c.ch = nil
	}
}

// eventsLoop tells waiting readers of each commit that moves the log on,
// until ctx ends.
func (a *App) eventsLoop(ctx context.Context) {
	sub, err := a.srv.Watch(ctx, eventLogName, nil)
	if err != nil {
		return
	}
	defer func() { _ = sub.Close() }()
	for {
		if _, err := sub.Next(ctx); err != nil {
			return
		}
		a.events.tell()
	}
}

// trimEvery is how often the log drops events grown too old.
const trimEvery = time.Hour

// eventsTrimLoop drops events grown too old, as the Node starts and then
// every trimEvery, until ctx ends.
func (a *App) eventsTrimLoop(ctx context.Context) {
	t := time.NewTicker(trimEvery)
	defer t.Stop()
	for {
		if err := a.trimEventLog(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("event log trim", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
