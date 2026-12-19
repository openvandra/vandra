package agentprocess

import (
	"unsafe"

	"golang.org/x/sys/unix"
)

func footprint(pid int) (uint64, bool) {
	// libproc's proc_pid_rusage uses PROC_INFO_CALL_PIDRUSAGE with
	// RUSAGE_INFO_V0. The fixed v0 record includes ri_phys_footprint.
	const pidRusage = 9
	var usage struct {
		uuid                                                            [16]byte
		user, system, idleWakeups, interrupts, pageins, wired, resident uint64
		physical, start, exit                                           uint64
	}
	_, _, errno := unix.Syscall6(unix.SYS_PROC_INFO, pidRusage, uintptr(pid), 0, 0, uintptr(unsafe.Pointer(&usage)), 0)
	return usage.physical, errno == 0
}
