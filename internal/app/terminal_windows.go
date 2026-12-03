package app

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/Bowl42/vandra/internal/app/internal/agentprocess"

	pty "github.com/aymanbagabas/go-pty"
	"golang.org/x/sys/windows"
)

func terminalIO(p pty.Pty) (io.ReadWriteCloser, error) { return p, nil }
func drainTerminal(p pty.Pty, _ io.ReadWriteCloser, drained <-chan struct{}) {
	_ = p.Close()
	<-drained
}

func terminalShell(context.Context) (string, error) {
	if name := os.Getenv("ComSpec"); filepath.IsAbs(name) {
		return name, nil
	}
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "cmd.exe"), nil
}

func startTerminal(cmd *pty.Cmd) (stop, cleanup func(), err error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_SUSPENDED}
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	job, err := agentprocess.OwnSuspended(cmd.Process.Pid)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, nil, err
	}
	return job.Kill, job.Kill, nil
}
