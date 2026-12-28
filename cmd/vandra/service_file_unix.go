//go:build !windows

package main

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
)

const maxServiceFileSize = 1 << 20

// readRegularFile opens path without following symlinks or blocking on special
// files such as FIFOs, verifies it is a regular file, and returns its contents
// and metadata.
func readRegularFile(path string) ([]byte, os.FileInfo, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, nil, fmt.Errorf("%s is a symlink", path)
		}
		return nil, nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, info, fmt.Errorf("%s is not a regular file", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxServiceFileSize+1))
	if err != nil {
		return nil, info, err
	}
	if len(data) > maxServiceFileSize {
		return nil, info, fmt.Errorf("%s is too large", path)
	}
	return data, info, nil
}

func ensurePrivateFile(path string) error {
	fd, err := syscall.Open(path, syscall.O_WRONLY|syscall.O_CREAT|syscall.O_APPEND|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0o600)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return fmt.Errorf("%s is a symlink", path)
		}
		if errors.Is(err, syscall.ENXIO) {
			return fmt.Errorf("%s is not a regular file", path)
		}
		return err
	}
	f := os.NewFile(uintptr(fd), path)
	info, statErr := f.Stat()
	if statErr != nil {
		_ = f.Close()
		return statErr
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return fmt.Errorf("%s is not a regular file", path)
	}
	chmodErr := f.Chmod(0o600)
	closeErr := f.Close()
	return cmp.Or(chmodErr, closeErr)
}
