//go:build !windows

package testwait

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
)

// Simulate reuse by putting an unrelated live group leader's PID in a
// stale marker. Cleanup must let that command exit normally.
func TestStaleWaitGroup(t *testing.T) {
	dir := t.TempDir()
	cmd := exec.Command("sleep", "0.3")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Run("cleanup", func(t *testing.T) {
		_, groups := shell(t, dir, "unused")
		if err := os.WriteFile(filepath.Join(dir, strconv.Itoa(cmd.Process.Pid)), nil, 0600); err != nil {
			t.Fatal(err)
		}
		if len(groups()) != 1 {
			t.Fatal("missing stale marker")
		}
	})
	if err := <-done; err != nil {
		t.Fatalf("cleanup signalled a reused group: %v", err)
	}
}

func TestWaitRequiresOwnGroup(t *testing.T) {
	script, groups := Shell(t, os.DevNull)
	if err := exec.Command("sh", "-c", script).Run(); err == nil || len(groups()) != 0 {
		t.Fatal("wait accepted an inherited process group")
	}
}
