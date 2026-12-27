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
	fd       int
	dir      string // absolute user path, without expanding parent symlinks
	dev, ino uint64
	once     sync.Once
}

func (l *dirLock) Dir() string {
	if l == nil {
		return ""
	}
	return l.dir
}

// verify confirms that l.dir still resolves to the exact directory inode held
// by this lock so writes, spawns, and cleanup never follow a changed symlink.
func (l *dirLock) verify() error {
	if l == nil {
		return nil
	}
	info, err := os.Lstat(l.dir)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrDirMoved, err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: %s is no longer a directory", ErrDirMoved, l.dir)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || uint64(st.Dev) != l.dev || uint64(st.Ino) != l.ino {
		return fmt.Errorf("%w: %s no longer refers to the locked directory", ErrDirMoved, l.dir)
	}
	return nil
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
// and records the directory's device and inode while preserving the caller's
// absolute path (so short symlink aliases stay within AF_UNIX path bounds).
func lockDir(dir string) (*dirLock, error) {
	absDir, err := filepath.Abs(filepath.Clean(dir))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidDir, err)
	}
	dirfd, dirSt, err := openSecureDirFD(absDir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = unix.Close(dirfd) }()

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
			return nil, fmt.Errorf("%w in %s", ErrDirLocked, absDir)
		}
		return nil, fmt.Errorf("node: lock %s: %w", absDir, err)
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
		fd:  lockfd,
		dir: absDir,
		dev: uint64(dirSt.Dev),
		ino: uint64(dirSt.Ino),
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
