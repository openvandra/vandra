//go:build !windows

package agentprocess

import (
	"io"
	"log/slog"
	"os"
	"time"

	pty "github.com/aymanbagabas/go-pty"
	"golang.org/x/sys/unix"
)

// Open a pollable master so closing a terminal interrupts both a blocked
// read and a write to a foreground program that stopped taking input.
func terminalIO(p pty.Pty) (io.ReadWriteCloser, error) {
	fd, err := unix.FcntlInt(p.Fd(), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	if err = unix.SetNonblock(fd, true); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	return os.NewFile(uintptr(fd), "terminal"), nil
}

func drainTerminal(p pty.Pty, stream io.ReadWriteCloser, drained <-chan struct{}) {
	_ = p.Close()
	// A background child may still hold the slave after its shell exited.
	select {
	case <-drained:
	case <-time.After(250 * time.Millisecond):
	}
	_ = stream.Close()
	<-drained
}

// go-pty makes the shell a session leader. The foreground pipeline and
// background jobs can each have a different process group in that session.
func startTerminal(cmd *pty.Cmd) (stop, cleanup func(), err error) {
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	root := cmd.Process
	return func() { _ = root.Kill() }, func() { killTerminalJobs(root.Pid) }, nil
}

func killTerminalJobs(sid int) {
	for {
		// Wait has already reaped the leader. If its PID is now a session
		// leader again, the old session no longer exists.
		if current, err := unix.Getsid(sid); err == nil && current == sid {
			return
		}
		killed := false
		err := terminalProcesses(func(pid int) {
			if group, err := unix.Getsid(pid); err != nil || group != sid {
				return
			}
			p, err := os.FindProcess(pid)
			if err != nil {
				return
			}
			defer func() { _ = p.Release() }()
			if group, err := unix.Getsid(pid); err == nil && group == sid && p.Kill() == nil {
				killed = true
			}
		})
		if err != nil {
			slog.Warn("could not enumerate terminal processes", "error", err)
			return
		}
		if !killed {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Redraw asks the kernel to signal the foreground group on this PTY.
// Changing only the unused pixel size triggers SIGWINCH without resizing
// the character grid or targeting a process group by a possibly stale ID.
// The caller serializes this with Resize.
func (p *PTY) Redraw() {
	_ = p.terminal.(pty.UnixPty).Control(func(fd uintptr) {
		size, err := unix.IoctlGetWinsize(int(fd), unix.TIOCGWINSZ)
		if err != nil {
			return
		}
		changed := *size
		changed.Xpixel ^= 1
		if unix.IoctlSetWinsize(int(fd), unix.TIOCSWINSZ, &changed) == nil {
			_ = unix.IoctlSetWinsize(int(fd), unix.TIOCSWINSZ, size)
		}
	})
}
