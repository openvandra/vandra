//go:build !windows

package main

import (
	"errors"
	"os"
	"syscall"
)

func checkServiceDirOwner(info os.FileInfo) error {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	if int(st.Uid) != os.Geteuid() {
		return errors.New("directory is not owned by the current user")
	}
	return nil
}
