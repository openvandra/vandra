//go:build linux || darwin

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

func TestExitRAMDiskIsDroppedOnCloseAndSweptAfterACrash(t *testing.T) {
	dir := t.TempDir()
	first, err := openRAMDisk(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(first.Close)
	if rel, err := filepath.Rel(dir, first.Path); err == nil && filepath.IsLocal(rel) {
		t.Fatalf("sessions would be kept under the Exit's dir: %s", first.Path)
	}
	projects := t.TempDir()
	link := filepath.Join(projects, "project")
	leftover := filepath.Join(first.Path, "agents", "claude", "engine", "kept", "session.jsonl")
	if err := os.Symlink(filepath.Dir(leftover), link); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(projects, "other")
	if err := os.Symlink(filepath.Join(dir, "missing"), other); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(leftover), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(leftover, []byte("synthetic transcript"), 0o600); err != nil {
		t.Fatal(err)
	}
	// An Exit that died never closed its disk: the next start of the same dir drops what it held.
	second, err := openRAMDisk(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(second.Close)
	sweepRAMLinks(projects, filepath.Join(second.Path, "agents", "claude", "engine"))
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Fatalf("stale project link survived: %v", err)
	}
	if _, err := os.Lstat(other); err != nil {
		t.Fatalf("unrelated project link lost: %v", err)
	}
	if _, err := os.Stat(leftover); !os.IsNotExist(err) {
		t.Fatalf("a dead Exit's session survived the next start: %v", err)
	}
	if err := os.WriteFile(filepath.Join(second.Path, "live"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	second.Close()
	if _, err := os.Stat(filepath.Join(second.Path, "live")); !os.IsNotExist(err) {
		t.Fatalf("closing the disk kept its files: %v", err)
	}
}

func TestExitRAMReapedWhenOwnerDies(t *testing.T) {
	const owner = "VANDRA_TEST_RAM_OWNER"
	if dir := os.Getenv(owner); dir != "" {
		disk, err := openRAMDisk(dir)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stdout.WriteString(disk.Path); err != nil {
			t.Fatal(err)
		}
		os.Exit(0) // No deferred Close.
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestExitRAMReapedWhenOwnerDies$")
	cmd.Env = append(os.Environ(), owner+"="+t.TempDir())
	out, err := cmd.Output()
	if err != nil || !filepath.IsAbs(string(out)) {
		t.Fatalf("starting owner: %v %q", err, out)
	}
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); {
		if _, err := os.Stat(string(out)); os.IsNotExist(err) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("orphaned session folder")
}

func init() {
	if len(os.Args) == 5 && os.Args[1] == pluginCommand && os.Args[2] == "exit-personal" && os.Getenv("VANDRA_TEST_RAM_PLUGIN") == "1" {
		if runAgentPlugin(os.Args[2:]) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
}

func TestHostedExitPluginStorage(t *testing.T) {
	dir, bin := t.TempDir(), t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VANDRA_TEST_RAM_PLUGIN", "1")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("PATH", bin)
	for _, id := range []string{"claude", "codex"} {
		if err := os.WriteFile(filepath.Join(bin, id), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	e, err := openExitEngines(t.Context(), dir, "", true, app.NativeSignIn{}, "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer e.close()
	if e.ram == nil {
		t.Fatal("RAM unavailable")
	}
	for _, id := range []string{"claude", "codex"} {
		if _, err := os.Stat(filepath.Join(e.ram.Path, "agents", id)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "vault", "claude", "native.key")); err != nil {
		t.Fatal(err)
	}
	if err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		switch rel {
		case ".", "vault", "vault/claude", "vault/claude/sealed":
			if entry.IsDir() {
				return nil
			}
		case "vault/claude/native.key", "vault/claude/.lock", "exit.db", "exit.db-wal", "exit.db-shm":
			if entry.Type().IsRegular() {
				return nil
			}
		}
		t.Errorf("unexpected persistent engine entry %q", rel)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "agents")); !os.IsNotExist(err) {
		t.Fatalf("persistent plugin state: %v", err)
	}
}

func TestExitRAMReleaseWithoutHelperCleanup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "owned")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	disk, err := watchRAM(path, "exit 1", func() error { return os.RemoveAll(path) })
	if err != nil {
		t.Fatal(err)
	}
	disk.Close()
	disk.Close()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("owner left storage behind: %v", err)
	}
}

func TestVaultOwnershipAndExclusion(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	lock, err := lockVault(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Close() }()
	if disk, other := exitStorage(dir, ""); disk != nil || other != nil {
		t.Fatal("second Exit obtained protected storage")
	}
	for _, name := range []string{"vault", "vault/claude", "vault/claude/.lock", "keys"} {
		root := t.TempDir()
		if err := os.Chmod(root, 0700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(t.TempDir(), path); err != nil {
			t.Fatal(err)
		}
		if f, err := lockVault(root); err == nil {
			_ = f.Close()
			t.Fatalf("followed %s", name)
		}
	}
}

func TestVaultCreationIsSyncedBeforeUse(t *testing.T) {
	var synced []string
	failing := ""
	defer func(original func(*os.Root, string) error) { syncDir = original }(syncDir)
	syncDir = func(_ *os.Root, name string) error {
		synced = append(synced, name)
		if name == failing {
			return errors.New("synthetic fsync failure")
		}
		return nil
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	lock, err := lockVault(dir)
	if err != nil || !slices.Equal(synced, []string{".", "vault"}) {
		t.Fatalf("vault entries not synced: %v %v", synced, err)
	}
	_ = lock.Close()
	failing = "vault"
	if f, err := lockVault(dir); err == nil {
		_ = f.Close()
		t.Fatal("vault used without its entries on disk")
	}
}
