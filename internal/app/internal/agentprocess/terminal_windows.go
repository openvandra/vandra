package agentprocess

import (
	"io"
	"syscall"

	pty "github.com/aymanbagabas/go-pty"
	"golang.org/x/sys/windows"
)

func terminalIO(p pty.Pty) (io.ReadWriteCloser, error) { return p, nil }
func drainTerminal(p pty.Pty, _ io.ReadWriteCloser, drained <-chan struct{}) {
	_ = p.Close()
	<-drained
}

func startTerminal(cmd *pty.Cmd) (stop, cleanup func(), err error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_SUSPENDED}
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	job, err := OwnSuspended(cmd.Process.Pid)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, nil, err
	}
	return job.Kill, job.Kill, nil
}

// ConPTY has no foreground process group to signal.
func (p *PTY) Redraw() {}
