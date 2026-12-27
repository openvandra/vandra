//go:build windows

package node

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"golang.org/x/sys/windows"
)

type dirLock struct {
	handle windows.Handle
	dir    string
	once   sync.Once
}

func (l *dirLock) Dir() string {
	if l == nil {
		return ""
	}
	return l.dir
}

func lockDir(dir string) (*dirLock, error) {
	dir = filepath.Clean(dir)
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	} else if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	if err := secureControlDir(dir); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidDir, err)
	}
	path := filepath.Join(dir, ownerLockName)
	utf16Path, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(
		utf16Path,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		nil,
		windows.OPEN_ALWAYS,
		windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrInvalidDir, ownerLockName, err)
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		_ = windows.CloseHandle(h)
		return nil, err
	}
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
		_ = windows.CloseHandle(h)
		return nil, fmt.Errorf("%w: %s must be a regular file", ErrInvalidDir, ownerLockName)
	}
	if info.NumberOfLinks > 1 {
		_ = windows.CloseHandle(h)
		return nil, fmt.Errorf("%w: %s must not have extra hard links", ErrInvalidDir, ownerLockName)
	}
	if err := checkControlPeer(path); err != nil {
		_ = windows.CloseHandle(h)
		return nil, fmt.Errorf("%w: %w", ErrInvalidDir, err)
	}
	var ov windows.Overlapped
	if err := windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &ov); err != nil {
		_ = windows.CloseHandle(h)
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
			return nil, fmt.Errorf("%w in %s", ErrDirLocked, dir)
		}
		return nil, fmt.Errorf("node: lock %s: %w", dir, err)
	}
	return &dirLock{handle: h, dir: dir}, nil
}

func (l *dirLock) Close() error {
	if l == nil {
		return nil
	}
	var err error
	l.once.Do(func() {
		var ov windows.Overlapped
		_ = windows.UnlockFileEx(l.handle, 0, 1, 0, &ov)
		err = windows.CloseHandle(l.handle)
	})
	return err
}

func isDeadSocketErr(err error) bool {
	return errors.Is(err, windows.WSAECONNREFUSED) || errors.Is(err, os.ErrNotExist)
}

func removeSameFile(path string, _ os.FileInfo) error {
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
