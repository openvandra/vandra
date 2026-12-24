package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExitRejectsPersistentStorage(t *testing.T) {
	// procfs can never be a tmpfs, even when the test tempdir is.
	if disk, err := openTmpfs("/proc", "vandra-test"); err == nil {
		disk.Close()
		t.Fatal("accepted a non-memory filesystem")
	}
}

func TestExitRAMIgnoresSquattedTmpfs(t *testing.T) {
	base, err := os.MkdirTemp("/dev/shm", "vandra-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(base) }()
	// Named as a stale generation, which the start sweeps away.
	target := t.TempDir()
	kept := filepath.Join(target, "kept")
	if err := os.WriteFile(kept, []byte("synthetic"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(base, "exit-123")); err != nil {
		t.Fatal(err)
	}
	disk, err := openTmpfs(base, "exit")
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	if filepath.Dir(disk.Path) != base || filepath.Base(disk.Path) == "exit-123" {
		t.Fatal("followed a link off tmpfs")
	}
	if _, err := os.Stat(kept); err != nil {
		t.Fatal("swept through a link off tmpfs")
	}
}
