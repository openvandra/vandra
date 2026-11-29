package claude

import (
	"os/exec"
	"syscall"
)

// runShell runs command as Claude Code runs a key helper here: as Node.js
// runs a command in a shell, with cmd.exe's own quoting.
func runShell(command string) (string, error) {
	cmd := exec.Command("cmd.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /d /s /c "` + command + `"`}
	out, err := cmd.Output()
	return string(out), err
}
