//go:build !windows

package claude

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestSealCrashRecovery(t *testing.T) {
	const stageEnv = "VANDRA_TEST_SEAL_STAGE"
	const vaultEnv = "VANDRA_TEST_SEAL_VAULT"
	k := &keptRun{ID: "12345678-1234-4567-8901-123456789012", Group: "synthetic", GrantID: "fixture"}
	key := bytes.Repeat([]byte{9}, 32)
	data := []byte("synthetic checkpoint")
	s := snapshot(k, []byte("binding"), uint64(len(data)))
	if stage := os.Getenv(stageEnv); stage != "" {
		a := &Agent{Vault: os.Getenv(vaultEnv)}
		a.sealStep = func(point string) {
			if point != stage {
				return
			}
			self, err := os.FindProcess(os.Getpid())
			if err != nil {
				t.Fatal(err)
			}
			if err = self.Kill(); err != nil {
				t.Fatal(err)
			}
		}
		if err := a.publish(t.Context(), s, key, data); err != nil {
			t.Fatal(err)
		}
		t.Fatal("publication did not stop")
	}
	for _, stage := range []string{"write", "file-sync", "rename", "dir-sync"} {
		t.Run(stage, func(t *testing.T) {
			v := t.TempDir()
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestSealCrashRecovery$")
			cmd.Env = append(os.Environ(), stageEnv+"="+stage, vaultEnv+"="+v)
			out, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != -1 {
				t.Fatalf("child was not killed: %v %s", err, out)
			}
			dir := filepath.Join(v, "sealed", k.ID)
			path := filepath.Join(dir, s.name())
			check := func() {
				t.Helper()
				_, err := os.Lstat(path)
				if stage == "write" || stage == "file-sync" {
					if !os.IsNotExist(err) {
						t.Fatal("visible before rename")
					}
					return
				}
				if err != nil || !bytes.Equal(data, (&Agent{Vault: v}).readSeal(s, key, sha256.Sum256(data))) {
					t.Fatal("renamed snapshot did not authenticate")
				}
			}
			check()
			a := newEngine(t)
			a.Vault = v
			if err := a.PrepareEngine(); err != nil {
				t.Fatal(err)
			}
			check()
			if files, err := filepath.Glob(filepath.Join(dir, ".tmp-*")); err != nil || len(files) != 0 {
				t.Fatal("startup left partial files")
			}
		})
	}
}

func TestSealDirectorySyncFailure(t *testing.T) {
	v := t.TempDir()
	a := &Agent{Vault: v}
	k := &keptRun{ID: newID(), Group: "synthetic", GrantID: "fixture"}
	data := []byte("synthetic data")
	key := bytes.Repeat([]byte{8}, 32)
	binding := []byte("current")
	s := snapshot(k, binding, uint64(len(data)))
	path := filepath.Join(v, "sealed", k.ID, s.name())
	var visible []byte
	a.sealSync = func(*os.Root) error {
		var err error
		visible, err = os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return os.ErrPermission
	}
	a.sealNative(t.Context(), k, bytes.Clone(key), data, binding)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("failed publication not removed")
	}
	// Recreate the visible bytes as if best-effort removal had failed.
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, visible, 0600); err != nil {
		t.Fatal(err)
	}
	a.sweepSeals(time.Now())
	if a.readSeal(s, key, sha256.Sum256(data)) != nil || !a.sealAvailable(newID()) {
		t.Fatal("sync failure must isolate just this ID")
	}
	restarted := &Agent{Vault: v}
	if !bytes.Equal(data, restarted.readSeal(s, key, sha256.Sum256(data))) {
		t.Fatal("surviving snapshot not authenticated after restart")
	}
}
