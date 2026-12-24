//go:build darwin || linux

package main

import (
	"log/slog"
	"os/exec"
	"syscall"
)

// The pipe closes even on SIGKILL. A generation has its own path so a
// late cleanup can never delete the next Exit's files.
func watchRAM(path, cleanup string, remove func() error) (*ramDisk, error) {
	cmd := exec.Command("/bin/sh", "-c", "trap '' HUP INT TERM; read -r line && exit 0; "+cleanup, "sh", path)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	pipe, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = pipe.Close()
		return nil, err
	}
	return &ramDisk{Path: path, release: func() {
		if remove() == nil {
			_, _ = pipe.Write([]byte("done\n"))
		}
		_ = pipe.Close()
		if err := cmd.Wait(); err != nil {
			slog.Warn("Exit session storage cleanup failed")
		}
	}}, nil
}
