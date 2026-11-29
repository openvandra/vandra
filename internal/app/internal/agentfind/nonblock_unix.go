//go:build !windows

package agentfind

import "golang.org/x/sys/unix"

const openNonblock = unix.O_NONBLOCK
