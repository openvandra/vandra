package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

const hdiutil = "/usr/bin/hdiutil"

var ramDevice = regexp.MustCompile(`^/dev/disk[0-9]+$`)

func mountedDevice(mount string) string {
	var st unix.Statfs_t
	if unix.Statfs(mount, &st) != nil || unix.ByteSliceToString(st.Mntonname[:]) != mount {
		return ""
	}
	return unix.ByteSliceToString(st.Mntfromname[:])
}

// RunExit holds the control socket for this Exit before opening engines.
// Only detach volumes bearing our marker and still mounted from that device.
func sweepRAM(prefix string) error {
	entries, err := os.ReadDir("/Volumes")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), prefix) {
			continue
		}
		mount := filepath.Join("/Volumes", entry.Name())
		dev := mountedDevice(mount)
		if !ramDevice.MatchString(dev) {
			continue
		}
		marker, err := os.ReadFile(filepath.Join(mount, ".vandra-exit"))
		if err == nil && string(marker) == dev {
			if err := exec.Command(hdiutil, "detach", "-force", mount).Run(); err != nil && mountedDevice(mount) == dev {
				return err
			}
		}
	}
	return nil
}

func openRAMDisk(dir string) (*ramDisk, error) {
	prefix := ramName(dir) + "-"
	if err := sweepRAM(prefix); err != nil {
		return nil, err
	}
	var generation [8]byte
	_, _ = rand.Read(generation[:])
	name := prefix + hex.EncodeToString(generation[:])
	mount := filepath.Join("/Volumes", name)
	// 512 MiB in 512-byte sectors.
	out, err := exec.Command(hdiutil, "attach", "-nomount", "ram://1048576").Output()
	if err != nil {
		return nil, errors.New("cannot attach Exit RAM disk")
	}
	dev := strings.TrimSpace(string(out))
	if !ramDevice.MatchString(dev) {
		return nil, errors.New("unexpected Exit RAM device")
	}
	owned := false
	defer func() {
		if !owned {
			_ = exec.Command(hdiutil, "detach", "-force", dev).Run()
		}
	}()
	// Request ownership on this mount: changing the system-wide ownership
	// database via enableOwnership normally requires root.
	if err := exec.Command("/sbin/newfs_hfs", "-U", strconv.Itoa(os.Geteuid()), "-G", strconv.Itoa(os.Getegid()), "-M", "700", "-v", name, dev).Run(); err != nil {
		return nil, errors.New("cannot format Exit RAM disk")
	}
	if err := exec.Command("/usr/sbin/diskutil", "mount", "-mountOptions", "owners,nobrowse", dev).Run(); err != nil {
		return nil, errors.New("cannot mount Exit RAM disk")
	}
	if mountedDevice(mount) != dev {
		return nil, errors.New("unexpected Exit RAM mount")
	}
	var st unix.Statfs_t
	if err := unix.Statfs(mount, &st); err != nil {
		return nil, err
	}
	if st.Flags&unix.MNT_IGNORE_OWNERSHIP != 0 {
		if err := exec.Command("/usr/sbin/diskutil", "enableOwnership", dev).Run(); err != nil {
			return nil, errors.New("cannot enable ownership on Exit RAM disk")
		}
		if unix.Statfs(mount, &st) != nil || st.Flags&unix.MNT_IGNORE_OWNERSHIP != 0 || mountedDevice(mount) != dev {
			return nil, errors.New("cannot verify Exit RAM disk ownership")
		}
	}
	var owner unix.Stat_t
	if unix.Lstat(mount, &owner) != nil || owner.Uid != uint32(os.Geteuid()) || owner.Mode&0o777 != 0o700 {
		return nil, errors.New("unexpected Exit RAM volume permissions")
	}
	if err := os.WriteFile(filepath.Join(mount, ".metadata_never_index"), nil, 0o600); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(mount, ".vandra-exit"), []byte(dev), 0o600); err != nil {
		return nil, err
	}
	path := filepath.Join(mount, "private")
	if err := os.Mkdir(path, 0o700); err != nil {
		return nil, err
	}
	disk, err := watchRAM(path, `exec /usr/bin/hdiutil detach -force "${1%/*}"`, func() error {
		if mountedDevice(mount) != dev {
			return nil
		}
		return exec.Command(hdiutil, "detach", "-force", mount).Run()
	})
	owned = err == nil
	return disk, err
}

func configuredRAM(dir, base string) (*ramDisk, error) {
	if base != "" {
		return nil, errors.New("custom tmpfs requires Linux")
	}
	return openRAMDisk(dir)
}

func swapStatus() string { return "encrypted" }

func checkMount(path string) bool {
	mount := filepath.Dir(path)
	var st unix.Statfs_t
	var owner unix.Stat_t
	return ramDevice.MatchString(mountedDevice(mount)) && unix.Statfs(mount, &st) == nil && st.Flags&unix.MNT_IGNORE_OWNERSHIP == 0 && unix.Lstat(mount, &owner) == nil && owner.Uid == uint32(os.Geteuid()) && owner.Mode&0777 == 0700
}
