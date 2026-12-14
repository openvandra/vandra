//go:build !windows

package safegit

import (
	"bytes"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

const program = "git"

// magics start ELF and Mach-O executables, Mach-O in either byte order
// and as a universal binary.
var magics = [][]byte{
	{0x7f, 'E', 'L', 'F'},
	{0xfe, 0xed, 0xfa, 0xce}, {0xfe, 0xed, 0xfa, 0xcf},
	{0xce, 0xfa, 0xed, 0xfe}, {0xcf, 0xfa, 0xed, 0xfe},
	{0xca, 0xfe, 0xba, 0xbe},
}

// native reports whether path is a regular file this process may execute
// and starts as a native executable. It never waits on a pipe.
func native(path string) bool {
	if unix.Access(path, unix.X_OK) != nil {
		return false
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return false
	}
	f := os.NewFile(uintptr(fd), path)
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	head := make([]byte, 4)
	if _, err := io.ReadFull(f, head); err != nil {
		return false
	}
	for _, m := range magics {
		if bytes.Equal(head, m) {
			return true
		}
	}
	return false
}
