//go:build !windows

package main

import (
	"context"
	"os"
	"os/signal"
	"runtime/pprof"
	"syscall"
)

// writeStacksOnSignal writes every goroutine's stack to standard error on
// SIGUSR1, until ctx ends, so a Node that stopped answering can be looked
// into without stopping it.
func writeStacksOnSignal(ctx context.Context) {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGUSR1)
	go func() {
		defer signal.Stop(signals)
		for {
			select {
			case <-signals:
				_ = pprof.Lookup("goroutine").WriteTo(os.Stderr, 2)
			case <-ctx.Done():
				return
			}
		}
	}()
}
