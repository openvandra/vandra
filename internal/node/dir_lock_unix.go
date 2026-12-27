//go:build !windows

package node

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
)

type dirLock struct {
	fd           int
	dir          string // canonical absolute directory pinned at lock time
	requestedDir string // caller-supplied path, used only for short AF_UNIX bind
	dev, ino     uint64
	once         sync.Once
}

func (l *dirLock) Dir() string {
	if l == nil {
		return ""
	}
	return l.dir
}

// controlSocketPath chooses a control socket path within AF_UNIX sun_path bounds.
// It prefers the pinned canonical directory; if that exceeds maxSocketPath, it
// falls back to the caller-supplied short alias only while it still resolves to
// the exact directory inode held by this lock.
func (l *dirLock) controlSocketPath() (string, error) {
	realPath := filepath.Join(l.dir, controlName)
	if len(realPath) <= maxSocketPath {
		return realPath, nil
	}
	if l.requestedDir != "" {
		aliasPath := filepath.Join(l.requestedDir, controlName)
		if len(aliasPath) <= maxSocketPath {
			info, err := os.Lstat(l.requestedDir)
			if err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
				if st, ok := info.Sys().(*syscall.Stat_t); ok && uint64(st.Dev) == l.dev && uint64(st.Ino) == l.ino {
					return aliasPath, nil
				}
			}
		}
	}
	return "", fmt.Errorf("node: %s is too long a path for the control socket: use a directory under %d bytes", realPath, maxSocketPath-len(controlName)-1)
}

func openSecureDirFD(dir string) (int, unix.Stat_t, error) {
	dir = filepath.Clean(dir)
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, unix.Stat_t{}, fmt.Errorf("%w: %w", ErrInvalidDir, err)
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		_ = unix.Close(fd)
		return -1, unix.Stat_t{}, err
	}
	if int(st.Uid) != os.Geteuid() {
		_ = unix.Close(fd)
		return -1, unix.Stat_t{}, fmt.Errorf("%w: state directory must be owned by the current user", ErrInvalidDir)
	}
	if err := unix.Fchmod(fd, 0o700); err != nil {
		_ = unix.Close(fd)
		return -1, unix.Stat_t{}, err
	}
	return fd, st, nil
}

// lockDir acquires an exclusive, non-blocking flock on owner.lock inside dir
// and pins the directory's canonical absolute path so parent symlink changes
// during execution cannot redirect later control, database, or plugin writes.
func lockDir(dir string) (*dirLock, error) {
	requested := filepath.Clean(dir)
	absDir, err := filepath.Abs(requested)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidDir, err)
	}
	dirfd, dirSt, err := openSecureDirFD(absDir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = unix.Close(dirfd) }()

	realDir, err := filepath.EvalSymlinks(absDir)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidDir, err)
	}
	realInfo, err := os.Lstat(realDir)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidDir, err)
	}
	realSt, ok := realInfo.Sys().(*syscall.Stat_t)
	if !ok || uint64(realSt.Dev) != uint64(dirSt.Dev) || uint64(realSt.Ino) != uint64(dirSt.Ino) {
		return nil, fmt.Errorf("%w: state directory changed during lock", ErrInvalidDir)
	}

	lockfd, err := unix.Openat(dirfd, ownerLockName, unix.O_RDWR|unix.O_CREAT|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrInvalidDir, ownerLockName, err)
	}
	var st unix.Stat_t
	if err := unix.Fstat(lockfd, &st); err != nil {
		_ = unix.Close(lockfd)
		return nil, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		_ = unix.Close(lockfd)
		return nil, fmt.Errorf("%w: %s must be a regular file", ErrInvalidDir, ownerLockName)
	}
	if int(st.Uid) != os.Geteuid() {
		_ = unix.Close(lockfd)
		return nil, fmt.Errorf("%w: %s must be owned by the current user", ErrInvalidDir, ownerLockName)
	}
	if st.Nlink != 1 {
		_ = unix.Close(lockfd)
		return nil, fmt.Errorf("%w: %s must not have extra hard links", ErrInvalidDir, ownerLockName)
	}
	if err := unix.Fchmod(lockfd, 0o600); err != nil {
		_ = unix.Close(lockfd)
		return nil, err
	}
	if err := unix.Flock(lockfd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = unix.Close(lockfd)
		if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
			return nil, fmt.Errorf("%w in %s", ErrDirLocked, realDir)
		}
		return nil, fmt.Errorf("node: lock %s: %w", realDir, err)
	}
	// Verify the directory entry still refers to the same inode we locked.
	var cur unix.Stat_t
	if err := unix.Fstatat(dirfd, ownerLockName, &cur, unix.AT_SYMLINK_NOFOLLOW); err != nil || cur.Dev != st.Dev || cur.Ino != st.Ino {
		_ = unix.Close(lockfd)
		if err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrInvalidDir, ownerLockName, err)
		}
		return nil, fmt.Errorf("%w: %s changed during lock", ErrInvalidDir, ownerLockName)
	}
	return &dirLock{
		fd:           lockfd,
		dir:          realDir,
		requestedDir: requested,
		dev:          uint64(dirSt.Dev),
		ino:          uint64(dirSt.Ino),
	}, nil
}

func (l *dirLock) Close() error {
	if l == nil {
		return nil
	}
	var err error
	l.once.Do(func() {
		err = unix.Close(l.fd)
	})
	return err
}

func isDeadSocketErr(err error) bool {
	return errors.Is(err, unix.ECONNREFUSED) || errors.Is(err, os.ErrNotExist)
}

func removeSameFile(path string, want os.FileInfo) error {
	cur, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if !os.SameFile(want, cur) {
		return fmt.Errorf("node: %s changed before cleanup", path)
	}
	return os.Remove(path)
}
