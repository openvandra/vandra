//go:build !windows

package agentprocess

import (
	"errors"
	"syscall"
)

// refused says nothing listens on the socket dialed.
func refused(err error) bool { return errors.Is(err, syscall.ECONNREFUSED) }
