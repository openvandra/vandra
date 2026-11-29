//go:build !windows

package main

import (
	"os"

	"golang.org/x/sys/unix"
)

// readyOut is the holder's standard output, which says once it is ready.
// Closing it puts /dev/null in its place, so that nothing later written
// there reaches a connection that took its number.
type readyOut struct{ *os.File }

func (r readyOut) Close() error {
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		return r.File.Close()
	}
	defer func() { _ = null.Close() }()
	return unix.Dup2(int(null.Fd()), int(r.Fd()))
}
