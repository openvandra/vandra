//go:build !darwin && !linux && !windows

package agentprocess

import (
	"errors"
	"net"
)

// startOf is not known here, so that nothing is ended by its process id.
func startOf(int) (uint64, bool, error) {
	return 0, false, errors.New("hold: when a process started is not known on this system")
}

func peerPid(net.Conn) int { return 0 }
