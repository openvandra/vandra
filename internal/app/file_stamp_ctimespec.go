//go:build darwin || freebsd || netbsd

package app

import (
	"os"
	"syscall"
)

// fileStamp is what tells the file f opened apart from another put in its
// place (its device and inode), and from itself changed in place with its
// time of change put back (the time its status last changed).
func fileStamp(_ *os.File, info os.FileInfo) (fileID, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fileID{}, false
	}
	return fileID{Dev: uint64(st.Dev), Inode: uint64(st.Ino), Change: st.Ctimespec.Nano()}, true
}
