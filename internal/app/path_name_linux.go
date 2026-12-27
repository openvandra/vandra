package app

import (
	"os"
	"strconv"
)

// openedName is the path the system has for the open file f.
func openedName(f *os.File) (string, error) {
	c, err := f.SyscallConn()
	if err != nil {
		return "", err
	}
	var name string
	var failed error
	if err := c.Control(func(fd uintptr) {
		name, failed = os.Readlink("/proc/self/fd/" + strconv.FormatUint(uint64(fd), 10))
	}); err != nil {
		return "", err
	}
	return name, failed
}
