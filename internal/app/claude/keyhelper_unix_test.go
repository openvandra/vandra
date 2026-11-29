//go:build !windows

package claude

import "os/exec"

// runShell runs command as Claude Code runs a key helper here.
func runShell(command string) (string, error) {
	out, err := exec.Command("/bin/sh", "-c", command).Output()
	return string(out), err
}
