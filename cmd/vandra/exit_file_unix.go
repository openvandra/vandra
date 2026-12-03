//go:build !windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

func openExitProviderFile(path string, secret bool) (*os.File, error) {
	required := "a regular file owned by the current uid, mode 0644 or stricter, in a parent directory without group/other write permission"
	mask := os.FileMode(0o022)
	if secret {
		required = "a regular file owned by the current uid, mode 0600 or stricter, in a parent directory without group/other write permission"
		mask = 0o077
	}
	reject := func() error { return fmt.Errorf("%s: requires %s", path, required) }
	// Do not block on a FIFO, or follow a replacement symlink.
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, fmt.Errorf("%s: requires %s: %w", path, required, err)
	}
	f := os.NewFile(uintptr(fd), path)
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("%s: requires %s: %w", path, required, err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || stat.Uid != uint32(os.Getuid()) || info.Mode().Perm()&mask != 0 {
		_ = f.Close()
		return nil, reject()
	}
	parent, err := os.Open(filepath.Dir(path))
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("%s: requires %s: %w", path, required, err)
	}
	parentInfo, err := parent.Stat()
	_ = parent.Close()
	if err != nil || !parentInfo.IsDir() || parentInfo.Mode().Perm()&0o022 != 0 {
		_ = f.Close()
		return nil, reject()
	}
	return f, nil
}
