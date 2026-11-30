//go:build unix

package app

import (
	"os"
	"syscall"
)

// openNoWait opens path non-blocking, so that a pipe or device does not
// hold the open; reading a regular file is not changed by it, and the
// flag is cleared besides.
func openNoWait(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	if c, err := f.SyscallConn(); err == nil {
		_ = c.Control(func(fd uintptr) { _ = syscall.SetNonblock(int(fd), false) })
	}
	return f, nil
}
