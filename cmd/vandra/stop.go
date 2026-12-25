package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/openvandra/vandra/internal/app"
)

// stopContext ends when the Node is to stop. An interrupt, as from a
// terminal or the app quitting, stops it for good: running turns are
// interrupted. SIGTERM, as service managers and restarts send, stops it
// for a while: agents that can carry on with their turns do, for the next
// Node to follow.
func stopContext() (context.Context, context.CancelCauseFunc) {
	ctx, stop := context.WithCancelCause(context.Background())
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	go func() {
		select {
		case sig := <-signals:
			if sig == syscall.SIGTERM {
				stop(app.ErrDetached)
			} else {
				stop(nil)
			}
		case <-ctx.Done():
		}
		signal.Stop(signals)
	}()
	return ctx, stop
}
