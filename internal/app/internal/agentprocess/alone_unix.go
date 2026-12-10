//go:build !windows

package agentprocess

import (
	"os/exec"
	"syscall"
)

// startAlone starts cmd in a session of its own, without a controlling
// terminal, so that nothing it runs can wait on one, as a login shell's
// startup files may; kill stops it with all it started.
func startAlone(cmd *exec.Cmd) (kill func(), err error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	pid := cmd.Process.Pid
	return func() { _ = syscall.Kill(-pid, syscall.SIGKILL) }, nil
}
