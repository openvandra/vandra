//go:build !windows

package bridge

import (
	"crypto/sha256"
	"encoding/binary"
	"os"
	"path/filepath"
	"syscall"
)

func RootID(path string) []byte {
	if path == "" {
		return nil
	}
	st, err := os.Lstat(path)
	if err != nil || st.Mode() != os.ModeDir|0700 {
		return nil
	}
	stat := st.Sys().(*syscall.Stat_t)
	if stat.Uid != uint32(os.Geteuid()) {
		return nil
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil
	}
	b := binary.BigEndian.AppendUint64(nil, uint64(stat.Dev))
	b = binary.BigEndian.AppendUint64(b, uint64(stat.Ino))
	sum := sha256.Sum256(append(b, real...))
	return sum[:]
}
