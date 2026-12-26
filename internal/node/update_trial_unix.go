//go:build !windows

package node

import (
	"os"
	"os/exec"
	"syscall"

	"github.com/openvandra/vandra/internal/apppb"
)

func errnoReason(e syscall.Errno) apppb.UpdateFailureReason {
	switch e {
	case syscall.ENOSPC, syscall.EDQUOT:
		return apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_NO_SPACE
	case syscall.ENOMEM:
		return apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_NO_MEMORY
	case syscall.EAGAIN, syscall.EMFILE, syscall.ENFILE, syscall.EROFS, syscall.EIO, syscall.ETXTBSY, syscall.EADDRINUSE, syscall.EADDRNOTAVAIL:
		return apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_SYSTEM
	}
	return 0
}

// startTrial starts cmd leading a process group; its context, and end once
// it has gone, end all of the group.
func startTrial(cmd *exec.Cmd) (end func(), err error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	kill := func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.Cancel = kill
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return func() { _ = kill() }, nil
}

// exitReason is why a trial that gave no report ended; 0 when its status
// alone does not say. A bad memory access that the Go runtime did not
// report (faulted) can be the machine's, in loading or reading the program.
func exitReason(s *os.ProcessState, faulted bool) apppb.UpdateFailureReason {
	status, ok := s.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() {
		return 0
	}
	switch status.Signal() {
	case syscall.SIGSEGV, syscall.SIGBUS:
		if !faulted {
			return 0
		}
		return apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_CRASHED
	case syscall.SIGILL:
		return apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_CRASHED
	}
	return apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_KILLED
}

func systemEnv() []string { return []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin"} }
