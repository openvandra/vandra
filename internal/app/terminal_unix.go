//go:build !windows

package app

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	proctail "github.com/Bowl42/vandra/internal/app/internal/tail"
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

// A service may inherit no SHELL, or one belonging to the program that
// installed it. Ask the host's account database for the Node user's shell.
func terminalShell(ctx context.Context) (string, error) {
	uid := strconv.Itoa(os.Geteuid())
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/getent", "passwd", uid)
	if runtime.GOOS == "darwin" {
		cmd = exec.CommandContext(ctx, "/usr/bin/dscacheutil", "-q", "user", "-a", "uid", uid)
	}
	out := proctail.New(16 << 10)
	cmd.Stdout = out
	if cmd.Run() == nil {
		record := out.Last(16 << 10)
		if runtime.GOOS == "darwin" {
			for line := range strings.SplitSeq(record, "\n") {
				if name, ok := strings.CutPrefix(line, "shell: "); ok && filepath.IsAbs(name) {
					return name, nil
				}
			}
		} else if name := passwdShell(strings.NewReader(record), uid); name != "" {
			return name, nil
		}
	}
	if f, err := os.Open("/etc/passwd"); err == nil {
		defer func() { _ = f.Close() }()
		if name := passwdShell(f, uid); name != "" {
			return name, nil
		}
	}
	if name := os.Getenv("SHELL"); filepath.IsAbs(name) {
		return name, nil
	}
	return "/bin/sh", nil
}

func passwdShell(r io.Reader, uid string) string {
	lines := bufio.NewScanner(r)
	for lines.Scan() {
		fields := strings.SplitN(lines.Text(), ":", 7)
		if len(fields) == 7 && fields[2] == uid && filepath.IsAbs(fields[6]) {
			return fields[6]
		}
	}
	return ""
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
