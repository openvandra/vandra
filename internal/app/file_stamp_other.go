//go:build !darwin && !linux

package app

import "os"

// fileStamp is none where the system does not say it: size and time of
// change alone tell the file, and its chunks' hashes its bytes.
func fileStamp(os.FileInfo) (ino uint64, ctime int64) { return 0, 0 }
