//go:build !windows

package app

import (
	"bufio"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	proctail "github.com/openvandra/vandra/internal/app/internal/tail"
)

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
