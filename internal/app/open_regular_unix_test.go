//go:build unix

package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A pipe in a file's place, with nothing writing to it, is refused at
// once, where opening it would wait forever.
func TestAPipeInAFilesPlaceIsRefusedWithoutWaiting(t *testing.T) {
	ctx := context.Background()
	u := uploads{dir: t.TempDir(), limit: 8 << 20, use: &storeUse{}}
	dir := t.TempDir()
	path := filepath.Join(dir, "big.bin")
	if err := os.WriteFile(path, make([]byte, 3<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	blob, _, err := u.show(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	pipe := filepath.Join(dir, "pipe")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(pipe, path); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	notWaiting(t, func() {
		if _, _, err := u.openRef(t.Context(), strings.TrimPrefix(blob, refPrefix)); rejected(err) != "gone" {
			t.Errorf("a pipe read as the file shown: %v", err)
		}
		if _, _, err := u.show(ctx, pipe); err == nil {
			t.Error("a pipe was shown")
		}
		if got := sniff(pipe); got != "" {
			t.Errorf("a pipe sniffed as %q", got)
		}
	})
}

func notWaiting(t *testing.T, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		f()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("waited on a pipe")
	}
}
