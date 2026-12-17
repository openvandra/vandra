//go:build !windows

package main

import (
	"os"

	"golang.org/x/sys/unix"
)

// Keep a private sink for filtered diagnostics. The runtime writes uncaught
// goroutine panics directly to descriptor 2, bypassing slog.
func diagnosticSink() *os.File {
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		os.Exit(1)
	}
	defer func() { _ = null.Close() }()
	fd, err := unix.Dup(2)
	if err != nil {
		os.Exit(1)
	}
	unix.CloseOnExec(fd)
	if unix.Dup2(int(null.Fd()), 2) != nil {
		os.Exit(1)
	}
	return os.NewFile(uintptr(fd), "diagnostics")
}
