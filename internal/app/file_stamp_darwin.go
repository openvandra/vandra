package app

import (
	"os"
	"syscall"
)

// fileStamp is what tells a file from another put in its place, or one
// changed in place without its time of change: its inode and the time
// its status last changed.
func fileStamp(info os.FileInfo) (ino uint64, ctime int64) {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return st.Ino, st.Ctimespec.Nano()
	}
	return 0, 0
}
