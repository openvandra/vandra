//go:build unix

package app

import (
	"errors"
	"os"
	"syscall"
)

// absentErrors say, too, that there is nothing at a path.
var absentErrors = []error{syscall.ENOTDIR}

func pathStat(path string) (os.FileInfo, error) { return os.Stat(path) }

func linkCount(_ *os.File, info os.FileInfo) (uint64, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return uint64(st.Nlink), true
}

// No Unix tells the other names of a file; checkLinks looks for them.
func linkNames(*os.File) ([]string, error) { return nil, errors.ErrUnsupported }

// A path without links reaches a file by its own directories.
func (g *pathFilter) blockedAlias(string, os.FileInfo) bool { return false }
