package hidden

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// Hide gives cmd a console of its own with no window, which what it starts
// shares, keeping the creation flags it has; one started with no console
// at all is left so. Set after any other SysProcAttr.
func Hide(cmd *exec.Cmd) *exec.Cmd {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	if cmd.SysProcAttr.CreationFlags&windows.DETACHED_PROCESS == 0 {
		cmd.SysProcAttr.CreationFlags |= windows.CREATE_NO_WINDOW
	}
	return cmd
}
