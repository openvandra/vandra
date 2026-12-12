package app

import (
	"bufio"
	"io"
	"io/fs"
	"os"
	"path"
	"strconv"
	"strings"

	"github.com/Bowl42/vandra/internal/apppb"
)

func readCgroup(r *apppb.MachineResources) {
	memberships, err := os.Open("/proc/self/cgroup")
	if err != nil {
		return
	}
	defer memberships.Close()
	groupMemory(r, memberships, os.DirFS("/sys/fs/cgroup"))
}

// A slice above the Node may be closer to its hard limit than the leaf.
// Check the visible hierarchy only, including a private namespace root.
func groupMemory(r *apppb.MachineResources, memberships io.Reader, root fs.FS) {
	lines := bufio.NewScanner(io.LimitReader(memberships, 64<<10))
	for lines.Scan() {
		dir, ok := strings.CutPrefix(lines.Text(), "0::/")
		if !ok {
			continue
		}
		if dir == "" {
			dir = "."
		}
		if !fs.ValidPath(dir) {
			return
		}
		for range 64 {
			sampleGroup(r, root, dir)
			if dir == "." {
				break
			}
			dir = path.Dir(dir)
		}
		return
	}
}

func sampleGroup(r *apppb.MachineResources, root fs.FS, dir string) {
	limit, ok := groupBytes(root, path.Join(dir, "memory.max"), "")
	if !ok || limit == 0 {
		return
	}
	used, ok := groupBytes(root, path.Join(dir, "memory.current"), "")
	if !ok {
		return
	}
	// Estimate the working set as Docker stats does. Counting inactive
	// file cache as busy can indefinitely hold a build after it finishes.
	cache, ok := groupBytes(root, path.Join(dir, "memory.stat"), "inactive_file")
	if !ok || cache > used {
		return
	}
	available := limit - min(used-cache, limit)
	fraction := float64(available) / float64(limit)
	if r.CgroupLimitBytes == nil {
		r.CgroupLimitBytes, r.CgroupAvailableBytes, r.CgroupAvailableFraction = &limit, &available, &fraction
		return
	}
	*r.CgroupLimitBytes = min(*r.CgroupLimitBytes, limit)
	*r.CgroupAvailableBytes = min(*r.CgroupAvailableBytes, available)
	*r.CgroupAvailableFraction = min(*r.CgroupAvailableFraction, fraction)
}

func groupBytes(root fs.FS, name, key string) (uint64, bool) {
	f, err := root.Open(name)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	lines := bufio.NewScanner(io.LimitReader(f, 64<<10))
	for lines.Scan() {
		value := lines.Text()
		if key != "" {
			var ok bool
			value, ok = strings.CutPrefix(value, key+" ")
			if !ok {
				continue
			}
		}
		n, err := strconv.ParseUint(value, 10, 64)
		return n, err == nil
	}
	return 0, false
}
