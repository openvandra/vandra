package app

import (
	"bytes"
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

// openedName is the path the system has for the open file f.
func openedName(f *os.File) (string, error) {
	var pin runtime.Pinner
	defer pin.Unpin()
	buf := new([unix.PathMax]byte)
	pin.Pin(buf)
	c, err := f.SyscallConn()
	if err != nil {
		return "", err
	}
	var failed error
	if err := c.Control(func(fd uintptr) {
		_, failed = unix.FcntlInt(fd, unix.F_GETPATH, int(uintptr(unsafe.Pointer(buf))))
	}); err != nil {
		return "", err
	}
	if failed != nil {
		return "", failed
	}
	name, _, _ := bytes.Cut(buf[:], []byte{0})
	return string(name), nil
}
