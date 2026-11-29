package claude

import (
	"time"

	"golang.org/x/sys/unix"
)

// zombie is the state of a process that has ended but is not yet reaped.
const zombie = 5

// processInfo is what the system says of process pid, if it runs.
func processInfo(pid int) (proc, bool) {
	k, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || k.Proc.P_pid != int32(pid) || k.Proc.P_stat == zombie {
		return proc{}, false
	}
	p := proc{
		start: time.Unix(int64(k.Proc.P_starttime.Sec), int64(k.Proc.P_starttime.Usec)*1000),
		name:  unix.ByteSliceToString(k.Proc.P_comm[:]),
	}
	if parent, err := unix.SysctlKinfoProc("kern.proc.pid", int(k.Eproc.Ppid)); err == nil {
		p.parent = unix.ByteSliceToString(parent.Proc.P_comm[:])
	}
	return p, true
}
