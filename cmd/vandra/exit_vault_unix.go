//go:build linux || darwin

package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"github.com/openvandra/vandra/internal/bridge"

	"golang.org/x/sys/unix"
)

func privateEntry(root *os.Root, name string, mode os.FileMode) error {
	st, err := root.Lstat(name)
	if err != nil {
		return err
	}
	if st.Mode() != mode || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return errors.New("unsafe Exit storage")
	}
	return nil
}

func lockVault(dir string) (*os.File, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	if err = privateEntry(root, ".", os.ModeDir|0700); err != nil {
		return nil, err
	}
	if err = privateEntry(root, "keys", os.ModeDir|0700); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	for _, name := range []string{"vault", "vault/claude"} {
		if err = root.Mkdir(name, 0700); err != nil && !os.IsExist(err) {
			return nil, err
		}
		if err = privateEntry(root, name, os.ModeDir|0700); err != nil {
			return nil, err
		}
	}
	// Quarantine moves kept sessions into the vault: its entries must
	// survive a power loss before any of them is moved.
	for _, name := range []string{".", "vault"} {
		if err = syncDir(root, name); err != nil {
			return nil, err
		}
	}
	const path = "vault/claude/.lock"
	f, err := root.OpenFile(path, os.O_CREATE|os.O_RDWR|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	if err = privateEntry(root, path, 0600); err == nil {
		err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

func exitStorage(dir, base string) (*ramDisk, *os.File) {
	lock, err := lockVault(dir)
	if err == nil {
		disk, err := configuredRAM(filepath.Clean(dir), base)
		if err == nil {
			return disk, lock
		}
		_ = lock.Close()
	}
	return nil, nil
}

func checkVault(lock *os.File, id []byte) bool {
	vault := filepath.Dir(lock.Name())
	if len(id) != 32 || !bytes.Equal(id, bridge.RootID(vault)) || len(bridge.RootID(filepath.Dir(vault))) != 32 {
		return false
	}
	held, err := lock.Stat()
	if err != nil {
		return false
	}
	current, err := os.Lstat(lock.Name())
	return err == nil && current.Mode() == 0600 && os.SameFile(held, current) && unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB) == nil
}

// syncDir flushes directory name of root; a variable, for tests to fail it.
var syncDir = func(root *os.Root, name string) error {
	d, err := root.Open(name)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
