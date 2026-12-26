//go:build unix

package app

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestPathReadLocalConfigUnixFailures(t *testing.T) {
	home := t.TempDir()
	okFile := filepath.Join(home, "work", "readme.txt")
	if err := os.MkdirAll(filepath.Dir(okFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(okFile, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}

	pf := newPathFiles()
	peer := keywire.Peer{Key: keywire.Key{26}, Role: keywire.RoleMember}

	runWithTimeout := func(t *testing.T, fn func()) {
		t.Helper()
		done := make(chan struct{})
		go func() {
			defer close(done)
			fn()
		}()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting on private-paths.json")
		}
	}

	t.Run("fifo-direct", func(t *testing.T) {
		stateDir := t.TempDir()
		fifo := filepath.Join(stateDir, privatePathsFileName)
		if err := syscall.Mkfifo(fifo, 0o600); err != nil {
			t.Fatal(err)
		}
		a := &App{Home: home, StateDir: stateDir}
		runWithTimeout(t, func() {
			if _, err := queryPathRead(t, a, pf, peer, &apppb.ReadPath{Path: okFile}); rejectionCode(err) != "forbidden" {
				t.Errorf("direct fifo: got %v, want forbidden", err)
			}
		})
	})

	t.Run("fifo-symlink", func(t *testing.T) {
		stateDir := t.TempDir()
		fifo := filepath.Join(t.TempDir(), "pipe")
		if err := syscall.Mkfifo(fifo, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(fifo, filepath.Join(stateDir, privatePathsFileName)); err != nil {
			t.Fatal(err)
		}
		a := &App{Home: home, StateDir: stateDir}
		runWithTimeout(t, func() {
			if _, err := queryPathRead(t, a, pf, peer, &apppb.ReadPath{Path: okFile}); rejectionCode(err) != "forbidden" {
				t.Errorf("symlink fifo: got %v, want forbidden", err)
			}
		})
	})

	t.Run("unreadable-file", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root ignores file mode 0000")
		}
		stateDir := t.TempDir()
		cfgPath := filepath.Join(stateDir, privatePathsFileName)
		if err := os.WriteFile(cfgPath, []byte(`{"config_names":["example"]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(cfgPath, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(cfgPath, 0o600) })
		a := &App{Home: home, StateDir: stateDir}
		if _, err := queryPathRead(t, a, pf, peer, &apppb.ReadPath{Path: okFile}); rejectionCode(err) != "forbidden" {
			t.Fatalf("unreadable config: got %v, want forbidden", err)
		}
	})

	for _, tc := range []struct {
		name    string
		body    string
		wantErr string
	}{
		{"unix-tilde-backslash", `{"paths":["~\\.example"]}`, "backslashes are not allowed"},
		{"unix-abs-backslash", `{"paths":["/tmp/a\\b"]}`, "backslashes are not allowed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gotErr error
			orig := logPrivatePathsWarn
			logPrivatePathsWarn = func(_ string, err error) { gotErr = err }
			t.Cleanup(func() { logPrivatePathsWarn = orig })

			stateDir := t.TempDir()
			cfgPath := filepath.Join(stateDir, privatePathsFileName)
			if err := os.WriteFile(cfgPath, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			a := &App{Home: home, StateDir: stateDir}
			if _, err := queryPathRead(t, a, pf, peer, &apppb.ReadPath{Path: okFile}); rejectionCode(err) != "forbidden" {
				t.Fatalf("case %s: got %v, want forbidden", tc.name, err)
			}
			if gotErr == nil || !strings.Contains(gotErr.Error(), tc.wantErr) {
				t.Fatalf("case %s: warn err = %v, want substring %q", tc.name, gotErr, tc.wantErr)
			}
		})
	}
}
