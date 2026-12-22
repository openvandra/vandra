//go:build darwin || linux

package claude

import (
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

func parentOf(t *testing.T, pid int) int {
	t.Helper()
	out, err := exec.Command("ps", "-o", "ppid=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		t.Fatal(err)
	}
	parent, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatal(err)
	}
	return parent
}

// freeze stops process pid where it is, and thaw has it go on.
func freeze(t *testing.T, pid int) { send(t, pid, syscall.SIGSTOP) }
func thaw(t *testing.T, pid int)   { send(t, pid, syscall.SIGCONT) }

func send(t *testing.T, pid int, s syscall.Signal) {
	t.Helper()
	if err := syscall.Kill(pid, s); err != nil {
		t.Fatal(err)
	}
}

// end ends process pid if it is there, with its group if it leads one.
func end(pid int) {
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	_ = syscall.Kill(pid, syscall.SIGKILL)
}
