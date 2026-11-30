//go:build !linux && !darwin && !freebsd && !netbsd && !openbsd && !dragonfly && !windows

package app

import "os"

// fileStamp is none where the system says none: a file shown by
// reference there is hashed as it is shown.
func fileStamp(*os.File, os.FileInfo) (fileID, bool) { return fileID{}, false }
