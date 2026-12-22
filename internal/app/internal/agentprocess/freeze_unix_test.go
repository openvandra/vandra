//go:build darwin || linux

package agentprocess

import (
	"syscall"
	"testing"
)

// freeze stops process pid where it is.
func freeze(t *testing.T, pid int) {
	t.Helper()
	if err := syscall.Kill(pid, syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
}

// end ends process pid if it is there, with its group if it leads one.
func end(pid int) {
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	_ = syscall.Kill(pid, syscall.SIGKILL)
}
