//go:build !windows

package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestBranchRejectsFIFO(t *testing.T) {
	root := t.TempDir()
	dot := filepath.Join(root, ".git")
	if err := os.Mkdir(dot, 0o755); err != nil {
		t.Fatal(err)
	}
	head := filepath.Join(dot, "HEAD")
	if err := exec.Command("mkfifo", head).Run(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if name, err := queryBranch(t, root); err != nil || name != "" {
			t.Errorf("FIFO HEAD: %q, %v", name, err)
		}
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("reading FIFO HEAD blocked")
	}
}
