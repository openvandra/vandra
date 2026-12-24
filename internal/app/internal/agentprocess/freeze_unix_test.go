//go:build darwin || linux

package agentprocess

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

// freeze stops process pid where it is.
func freeze(t *testing.T, pid int) {
	t.Helper()
	if err := syscall.Kill(pid, syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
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

// end ends process pid if it is there, with its group if it leads one.
func end(pid int) {
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	_ = syscall.Kill(pid, syscall.SIGKILL)
}
