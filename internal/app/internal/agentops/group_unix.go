//go:build !windows

package agentops

import (
	"os/exec"
	"syscall"
	"time"
)

// group runs cmd in a session, and so a process group, of its own, which
// a stop signals whole, and kills whole after killAfter. Without the
// Node's terminal, a vendor's installer that would ask on /dev/tty
// takes its default instead of waiting for an answer.
func group(cmd *exec.Cmd, killAfter time.Duration) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error {
		pid := cmd.Process.Pid
		_ = syscall.Kill(-pid, syscall.SIGTERM)
		time.AfterFunc(killAfter, func() { _ = syscall.Kill(-pid, syscall.SIGKILL) })
		return nil
	}
	cmd.WaitDelay = killAfter + time.Second
}
