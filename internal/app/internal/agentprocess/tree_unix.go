//go:build !windows

package agentprocess

import (
	"os/exec"
	"syscall"
)

// Tree owns a process group, including descendants left after its leader exits.
type Tree struct{ pid int }

func Start(cmd *exec.Cmd) (*Tree, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &Tree{pid: cmd.Process.Pid}, nil
}

// StartTied starts cmd as Start does, and has it killed where the system
// can when this process dies first, as Linux does; elsewhere its caller
// kills it as it ends.
func StartTied(cmd *exec.Cmd) (*Tree, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	tie(cmd.SysProcAttr)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &Tree{pid: cmd.Process.Pid}, nil
}

func (t *Tree) Terminate() { _ = syscall.Kill(-t.pid, syscall.SIGTERM) }
func (t *Tree) Kill()      { _ = syscall.Kill(-t.pid, syscall.SIGKILL) }

// KillAgent stops the agent a holder runs as pid, with what it started,
// for when its holder does not.
func KillAgent(pid int) { _ = syscall.Kill(-pid, syscall.SIGKILL) }
