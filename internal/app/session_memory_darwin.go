package app

import "golang.org/x/sys/unix"

func sessionMemory() uint64 {
	size, _ := unix.SysctlUint64("hw.memsize")
	return size
}
