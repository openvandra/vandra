//go:build !windows

package node

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"syscall"
)

func secureControlDir(dir string) error {
	fd, _, err := openSecureDirFD(dir)
	if err != nil {
		return err
	}
	return syscall.Close(fd)
}

func checkControlDir(dir string) error {
	dir = filepath.Clean(dir)
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || int(info.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() || info.Mode().Perm() != 0700 {
		return errors.New("node: state directory is not private to the current user")
	}
	return nil
}

func checkControlPeer(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSocket == 0 || int(info.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
		return errors.New("node: expected a control socket owned by the current user")
	}
	return nil
}

// Publish the socket only after chmod, without changing the process umask.
// The temporary suffix fits in the space reserved for control.sock.
func bindControl(path string) (net.Listener, error) {
	dir, err := os.MkdirTemp(filepath.Dir(path), "")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.Remove(dir) }()
	tmp := filepath.Join(dir, "s")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: tmp, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err = os.Chmod(tmp, 0600); err == nil {
		// A competing listener must not be replaced.
		err = os.Link(tmp, path)
	}
	if err != nil {
		_ = ln.Close()
		return nil, err
	}
	ln.SetUnlinkOnClose(false)
	_ = os.Remove(tmp)
	info, _ := os.Lstat(path)
	return &controlListener{UnixListener: ln, path: path, info: info}, nil
}

type controlListener struct {
	*net.UnixListener
	path      string
	info      os.FileInfo
	lock      *dirLock
	ownsLock  bool
	closeOnce sync.Once
}

func (l *controlListener) Close() error {
	var err error
	l.closeOnce.Do(func() {
		err = l.UnixListener.Close()
		if err == nil && (l.lock == nil || l.lock.verify() == nil) {
			if l.info != nil {
				_ = removeSameFile(l.path, l.info)
			} else {
				_ = os.Remove(l.path)
			}
		}
		if l.ownsLock && l.lock != nil {
			_ = l.lock.Close()
		}
	})
	return err
}

func (l *controlListener) Accept() (net.Conn, error) {
	for {
		c, err := l.AcceptUnix()
		if err != nil {
			return nil, err
		}
		if checkControlUID(c, os.Geteuid()) == nil {
			return c, nil
		}
		_ = c.Close()
	}
}

func checkControlUID(c net.Conn, want int) error {
	raw, err := c.(*net.UnixConn).SyscallConn()
	if err != nil {
		return err
	}
	var uid int
	var peerErr error
	if err := raw.Control(func(fd uintptr) { uid, peerErr = controlPeerUID(int(fd)) }); err != nil {
		return err
	}
	if peerErr != nil {
		return peerErr
	}
	if uid != want {
		return errors.New("node: control peer is not the current user")
	}
	return nil
}
