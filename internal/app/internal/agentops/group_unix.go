//go:build !windows

package agentops

import (
	"os/exec"
	"syscall"
	"time"
)

// group runs cmd in a process group of its own, which a stop signals
// whole, and kills whole after killAfter.
func group(cmd *exec.Cmd, killAfter time.Duration) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		pid := cmd.Process.Pid
		_ = syscall.Kill(-pid, syscall.SIGTERM)
		time.AfterFunc(killAfter, func() { _ = syscall.Kill(-pid, syscall.SIGKILL) })
		return nil
	}
	cmd.WaitDelay = killAfter + time.Second
}
