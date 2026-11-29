package agentprocess

import (
	"syscall"

	"golang.org/x/sys/windows"
)

// detached keeps a holder off the Node's console, whose Ctrl+C would reach
// it, and out of its process group.
func detached() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS}
}
