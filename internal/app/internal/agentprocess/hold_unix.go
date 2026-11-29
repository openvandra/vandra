//go:build !windows

package agentprocess

import "syscall"

// detached keeps a holder out of the Node's process group, which a
// terminal's interrupt or a service manager stopping the Node reaches.
func detached() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setpgid: true} }
