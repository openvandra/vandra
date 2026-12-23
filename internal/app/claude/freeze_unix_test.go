//go:build darwin || linux

package claude

import (
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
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
func freeze(t *testing.T, pid int) {
	t.Helper()
	send(t, pid, syscall.SIGSTOP)
	// Its threads stop a little later, one by one: until then it may answer.
	args := []string{"-o", "state=", "-p", strconv.Itoa(pid)}
	if runtime.GOOS == "linux" {
		args = append(args, "-L")
	}
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		out, err := exec.Command("ps", args...).Output()
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(strings.Fields(string(out)), func(s string) bool { return s[0] != 'T' }) {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("process %d is not stopped: %s", pid, out)
		}
	}
}

func thaw(t *testing.T, pid int) { send(t, pid, syscall.SIGCONT) }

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
