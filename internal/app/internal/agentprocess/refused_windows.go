package agentprocess

import (
	"errors"

	"golang.org/x/sys/windows"
)

// refused says nothing listens on the socket dialed: Windows says so of a
// socket file left behind and of none at all alike.
func refused(err error) bool { return errors.Is(err, windows.WSAECONNREFUSED) }
