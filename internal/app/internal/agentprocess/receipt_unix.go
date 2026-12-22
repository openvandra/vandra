//go:build !windows

package agentprocess

import (
	"os"

	"golang.org/x/sys/unix"
)

// openReceipt opens a receipt file for reading without following a link
// or waiting on a pipe put in its place.
func openReceipt(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
}
