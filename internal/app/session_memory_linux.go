package app

import (
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

func sessionMemory() uint64 {
	var info unix.Sysinfo_t
	var size uint64
	if unix.Sysinfo(&info) == nil {
		size = uint64(info.Totalram) * uint64(info.Unit)
	}
	// A container can see all host RAM but have a smaller memory budget.
	for _, path := range []string{"/sys/fs/cgroup/memory.max", "/sys/fs/cgroup/memory/memory.limit_in_bytes"} {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if n, err := strconv.ParseUint(strings.TrimSpace(string(raw)), 10, 64); err == nil && n > 0 && (size == 0 || n < size) {
			size = n
		}
	}
	return size
}
