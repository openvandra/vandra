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
	switch err := syscall.Kill(pid, syscall.SIGKILL); {
	case err == nil, err == syscall.ESRCH:
		return nil
	case err == syscall.EPERM && !i.running():
		// It has ended and is not reaped, its holder being wedged: macOS
		// then refuses, where nothing else of its group is left.
		return nil
	default:
		return err
	}
}

// holderTakesAgent says whether the agent ends with its holder. Here it
// goes on by itself, and with its holder gone nothing would find it.
const holderTakesAgent = false

// findAgents lists what a holder runs; a variable for tests.
var findAgents = ledBy

// agentsOf is what holder runs, each leading a group of its own as Start
// has it.
func agentsOf(ctx context.Context, holder identity) ([]identity, error) {
	pids, err := findAgents(ctx, holder.pid)
	if err != nil {
		return nil, err
	}
	var agents []identity
	for _, pid := range pids {
		agents = append(agents, identify(pid))
	}
	// Were its id another's by now, these would be that one's.
	if err := holder.confirm(); err != nil {
		return nil, err
	}
	return agents, nil
}
