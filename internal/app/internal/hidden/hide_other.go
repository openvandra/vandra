//go:build !windows

package hidden

import "os/exec"

// Hide is for Windows; elsewhere a program opens no window by starting.
func Hide(cmd *exec.Cmd) *exec.Cmd { return cmd }
