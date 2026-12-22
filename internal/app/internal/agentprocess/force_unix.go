//go:build !windows

package agentprocess

import (
	"context"
	"syscall"
)

// kill ends i, and the group it leads if group is set. The system has no
// way to check and signal in one step: only an id given away in the moment
// between would be mistaken.
func (i identity) kill(group bool) error {
	if err := i.confirm(); err != nil {
		return err
	}
	pid := i.pid
	if group {
		pid = -pid
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil && err != syscall.ESRCH {
		return err
	}
	return nil
}

// agentsOf is what process holder runs, each leading a group of its own as
// Start has it.
func agentsOf(ctx context.Context, holder int) ([]identity, error) {
	procs, err := list(ctx)
	if err != nil {
		return nil, err
	}
	var agents []identity
	for _, p := range procs {
		if p.parent == holder && p.group == p.pid {
			agents = append(agents, identify(p.pid))
		}
	}
	return agents, nil
}
