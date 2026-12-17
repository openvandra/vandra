package main

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"

	"golang.org/x/sys/unix"
)

func openRAMDisk(dir string) (*ramDisk, error) {
	return openTmpfs("/dev/shm", ramName(dir))
}

func openTmpfs(base, name string) (*ramDisk, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(base, &st); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(base) || filepath.Clean(base) != base || int64(st.Type)&0xffffffff != unix.TMPFS_MAGIC || uint64(st.Bavail)*uint64(st.Bsize) < 256<<20 {
		return nil, errors.New("hosted Exit needs a memory filesystem")
	}
	if real, err := filepath.EvalSymlinks(base); err != nil || real != base {
		return nil, errors.New("invalid Exit tmpfs path")
	}
	if base != "/dev/shm" {
		if err := privateTmpfs(base, st); err != nil {
			return nil, err
		}
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		return nil, err
	}
	generation := regexp.MustCompile("^" + regexp.QuoteMeta(name) + "-[0-9]+$")
	for _, e := range entries {
		if !e.IsDir() || !generation.MatchString(e.Name()) {
			continue
		}
		path := filepath.Join(base, e.Name())
		if privateTmpfs(path, st) == nil {
			if err := os.RemoveAll(path); err != nil {
				return nil, err
			}
		}
	}
	path, err := os.MkdirTemp(base, name+"-")
	if err != nil {
		return nil, err
	}
	if err := privateTmpfs(path, st); err != nil {
		_ = os.Remove(path)
		return nil, err
	}
	disk, err := watchRAM(path, `exec /bin/rm -rf -- "$1"`, func() error { return os.RemoveAll(path) })
	if err != nil {
		_ = os.Remove(path)
	}
	return disk, err
}

func privateTmpfs(root string, st unix.Statfs_t) error {
	var info unix.Stat_t
	if err := unix.Lstat(root, &info); err != nil {
		return err
	}
	if info.Mode&unix.S_IFMT != unix.S_IFDIR || info.Mode&0o777 != 0o700 || info.Uid != uint32(os.Geteuid()) {
		return errors.New("hosted Exit session directory is not private")
	}
	var mounted unix.Statfs_t
	if err := unix.Statfs(root, &mounted); err != nil {
		return err
	}
	if mounted.Fsid != st.Fsid || mounted.Type != st.Type {
		return errors.New("unexpected filesystem under Exit memory directory")
	}
	return nil
}

func configuredRAM(dir, base string) (*ramDisk, error) {
	if base != "" {
		return openTmpfs(base, ramName(dir))
	}
	if disk, err := openTmpfs("/run/vandra-exit", ramName(dir)); err == nil {
		return disk, nil
	}
	return openRAMDisk(dir)
}

func checkMount(path string) bool {
	var st unix.Statfs_t
	return unix.Statfs(filepath.Dir(path), &st) == nil && int64(st.Type)&0xffffffff == unix.TMPFS_MAGIC && privateTmpfs(path, st) == nil
}
