//go:build !windows

package agentprocess

import (
	"syscall"
	"testing"
	"time"
)

func assertGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatalf("child %d survived tree termination", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
