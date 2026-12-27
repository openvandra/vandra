//go:build unix

package node

import (
	"errors"
	"os"
	"syscall"
)

// openRegularUpload opens a regular file without blocking on FIFOs or
// devices and without following a final symlink, then clears O_NONBLOCK.
func openRegularUpload(path string) (*os.File, os.FileInfo, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, nil, errors.New("attachment must be a regular file (symlinks are not allowed)")
		}
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, nil, errors.New("attachment must be a regular file")
	}
	if c, err := f.SyscallConn(); err == nil {
		_ = c.Control(func(fd uintptr) { _ = syscall.SetNonblock(int(fd), false) })
	}
	return f, info, nil
}
