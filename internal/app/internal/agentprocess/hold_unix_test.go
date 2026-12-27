//go:build darwin || linux

package agentprocess

import (
	"context"
	"errors"
	"net"
	"os"
	"syscall"
	"testing"
)

func TestCancelBeforeAttachReleasesInheritedLock(t *testing.T) {
	spec := echoSpec(t)
	dir := t.TempDir()
	open := func() *os.File {
		t.Helper()
		f, err := os.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = f.Close() })
		return f
	}
	lock, peer := open(), open()
	tryLock := func(f *os.File) error {
		return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	}
	if err := tryLock(lock); err != nil {
		t.Fatal(err)
	}
	spec.ExtraFiles = []*os.File{lock}

	// Attach dials only after Start. Drop the parent's copy so the child
	// alone holds the lock when the caller cancels.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dial := dialSocket
	defer func() { dialSocket = dial }()
	busy := make(chan error, 1)
	dialSocket = func(ctx context.Context, socket string) (net.Conn, error) {
		if socket != spec.Socket {
			return dial(ctx, socket)
		}
		_ = lock.Close()
		busy <- tryLock(peer)
		cancel()
		return nil, context.Canceled
	}
	if _, err := Hold(ctx, nil, spec); !errors.Is(err, context.Canceled) {
		t.Fatalf("starting temporary agent: %v", err)
	}
	if err := <-busy; !errors.Is(err, syscall.EWOULDBLOCK) {
		t.Fatalf("child did not retain the lock before cancellation: %v", err)
	}
	if err := tryLock(peer); err != nil {
		t.Fatalf("lock still held after cancellation: %v", err)
	}
	if _, err := os.Lstat(spec.Socket); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("holder socket after cancellation: %v", err)
	}
}
