//go:build !windows

package node

import (
	"errors"
	"os"
	"os/exec"
	"syscall"

	"github.com/Bowl42/vandra/internal/apppb"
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

// errBadArch and errBadMachO are macOS's, for a program of another
// processor or none at all.
const (
	errBadArch  = syscall.Errno(86)
	errBadMachO = syscall.Errno(88)
)

// notLoadable says the system knows no way to run the program.
func notLoadable(err error) bool {
	return errors.Is(err, syscall.ENOEXEC) || onDarwin && (errors.Is(err, errBadArch) || errors.Is(err, errBadMachO))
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
// alone does not say.
func exitReason(s *os.ProcessState) apppb.UpdateFailureReason {
	status, ok := s.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() {
		return 0
	}
	switch status.Signal() {
	case syscall.SIGSEGV, syscall.SIGABRT, syscall.SIGBUS, syscall.SIGILL, syscall.SIGFPE, syscall.SIGTRAP, syscall.SIGSYS:
		return apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_CRASHED
	}
	return apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_KILLED
}

func systemEnv() []string { return []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin"} }
