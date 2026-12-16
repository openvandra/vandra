package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestExitRAMOwnership(t *testing.T) {
	disk, err := openRAMDisk(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	mount := filepath.Dir(disk.Path)
	var st unix.Statfs_t
	if err := unix.Statfs(mount, &st); err != nil {
		t.Fatal(err)
	}
	var info unix.Stat_t
	if err := unix.Lstat(disk.Path, &info); err != nil {
		t.Fatal(err)
	}
	t.Logf("flags=%#x ignoreOwnership=%t private=%#o uid=%d euid=%d", st.Flags, st.Flags&unix.MNT_IGNORE_OWNERSHIP != 0, info.Mode&0o777, info.Uid, os.Geteuid())
	if st.Flags&unix.MNT_IGNORE_OWNERSHIP != 0 || info.Mode&0o777 != 0o700 || info.Uid != uint32(os.Geteuid()) {
		t.Fatal("RAM storage is not private")
	}
	out, err := exec.Command("/usr/sbin/diskutil", "info", mountedDevice(mount)).Output()
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(out)) {
		if strings.Contains(line, "Owners:") {
			t.Log(strings.TrimSpace(line))
		}
	}
}
