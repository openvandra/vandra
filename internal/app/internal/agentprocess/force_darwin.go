package agentprocess

import (
	"net"
	"syscall"

	"golang.org/x/sys/unix"
)

// zombie is the state of a process that has ended but is not yet reaped.
const zombie = 5

// startOf is when process pid started, and whether it has ended.
func startOf(pid int) (started uint64, ended bool, err error) {
	k, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || k.Proc.P_pid != int32(pid) {
		if syscall.Kill(pid, 0) == syscall.ESRCH {
			return 0, false, errGone
		}
		if err == nil {
			err = unix.EIO
		}
		return 0, false, err
	}
	at := k.Proc.P_starttime
	return uint64(at.Sec)*1e6 + uint64(at.Usec), k.Proc.P_stat == zombie, nil
}

// peerPid is the process serving c, zero where the system does not say.
func peerPid(c net.Conn) (pid int) {
	u, ok := c.(*net.UnixConn)
	if !ok {
		return 0
	}
	raw, err := u.SyscallConn()
	if err != nil {
		return 0
	}
	_ = raw.Control(func(fd uintptr) {
		pid, err = unix.GetsockoptInt(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERPID)
	})
	if err != nil {
		return 0
	}
	return pid
}
