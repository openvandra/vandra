package claude

import (
	"bytes"
	"os"
	"strconv"
	"strings"
	"time"
)

// clockTicks is the kernel's USER_HZ, the unit of a process's start time,
// 100 on every architecture Linux runs on.
const clockTicks = 100

// processInfo is what /proc says of process pid, if it runs.
func processInfo(pid int) (proc, bool) {
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return proc{}, false
	}
	// The name is in parentheses and may hold any byte; the fields after
	// it are separated by spaces.
	open, end := bytes.IndexByte(stat, '('), bytes.LastIndexByte(stat, ')')
	if open < 0 || end < open {
		return proc{}, false
	}
	fields := strings.Fields(string(stat[end+1:]))
	// state ppid ... starttime is the 20th field after the name. One that
	// has ended but is not yet reaped (Z) or is being (X) runs no more.
	if len(fields) < 20 || fields[0] == "Z" || fields[0] == "X" {
		return proc{}, false
	}
	ticks, err := strconv.ParseInt(fields[19], 10, 64)
	if err != nil {
		return proc{}, false
	}
	p := proc{name: string(stat[open+1 : end]), start: boot().Add(time.Duration(ticks) * time.Second / clockTicks)}
	if comm, err := os.ReadFile("/proc/" + fields[1] + "/comm"); err == nil {
		p.parent = strings.TrimSuffix(string(comm), "\n")
	}
	return p, true
}

// boot is when the system started, from /proc/stat's btime.
func boot() time.Time {
	stat, err := os.ReadFile("/proc/stat")
	if err != nil {
		return time.Time{}
	}
	for line := range strings.Lines(string(stat)) {
		if v, ok := strings.CutPrefix(line, "btime "); ok {
			if s, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
				return time.Unix(s, 0)
			}
		}
	}
	return time.Time{}
}
