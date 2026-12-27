//go:build unix

package node

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestUploadFileRejectsFIFOAndSymlinkWithoutBlocking(t *testing.T) {
	dir := t.TempDir()

	// 1. Named pipe with no writer MUST be rejected immediately without blocking.
	fifo := filepath.Join(dir, "pipe.fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, _, err := UploadFile(ctx, shortDir(t), fifo)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "regular file") {
			t.Fatalf("fifo err = %v, want regular file refusal", err)
		}
	case <-time.After(400 * time.Millisecond):
		t.Fatal("UploadFile blocked opening FIFO")
	}

	// 2. Symlink to a regular file MUST be rejected (no symlink following).
	target := filepath.Join(dir, "real.txt")
	if err := os.WriteFile(target, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.txt")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	_, _, err := UploadFile(t.Context(), shortDir(t), link)
	if err == nil || !strings.Contains(err.Error(), "regular file") && !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("symlink err = %v, want refusal before dialing", err)
	}
}
