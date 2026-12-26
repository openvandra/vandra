//go:build windows

package agentops

import (
	"os/exec"
	"strconv"
	"syscall"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/hidden"
)

// group starts cmd in a process group of its own and, stopped, ends its
// whole tree: Windows has no signal to ask it to end first, so the tree
// is ended at once.
func group(cmd *exec.Cmd, killAfter time.Duration) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
	hidden.Hide(cmd)
	cmd.Cancel = func() error {
		kill := hidden.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid))
		return kill.Run()
	}
	cmd.WaitDelay = killAfter + time.Second
}
