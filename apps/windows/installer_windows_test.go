package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// Setup launches a copy of the test executable as the installed desktop app.
func TestMain(m *testing.M) {
	if event := os.Getenv("VANDRA_TEST_QUIT_EVENT"); event != "" && len(os.Args) == 2 && os.Args[1] == "--quit" {
		h, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, utf16(event))
		if err != nil || windows.SetEvent(h) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// Set VANDRA_TEST_SETUP to a built installer on a disposable Windows runner.
// A successful install writes the current user's shortcuts and registry keys.
func TestSilentUpgrade(t *testing.T) {
	setup := os.Getenv("VANDRA_TEST_SETUP")
	if setup == "" {
		t.Skip("requires a disposable Windows runner and VANDRA_TEST_SETUP")
	}
	root := t.TempDir()
	t.Setenv("TMP", root)
	t.Setenv("TEMP", root)
	dir := filepath.Join(root, "installed")
	for _, sub := range []string{"bin", "web"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0700); err != nil {
			t.Fatal(err)
		}
	}
	app, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	old := map[string][]byte{"Vandra.exe": app, `bin\vandra.exe`: []byte("old node"), `web\index.html`: []byte("old page")}
	for path, content := range old {
		if err := os.WriteFile(filepath.Join(dir, path), content, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, blocked := range []bool{true, false} {
		desktop, err := windows.CreateMutex(nil, false, utf16(instance))
		if err != nil {
			t.Fatal(err)
		}
		event := fmt.Sprintf(`Local\Vandra.Test.Quit.%d.%t`, os.Getpid(), blocked)
		t.Setenv("VANDRA_TEST_QUIT_EVENT", event)
		quit, err := windows.CreateEvent(nil, 0, 0, utf16(event))
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		cmd := exec.CommandContext(ctx, setup, "/S", "/D="+dir)
		if err := cmd.Start(); err != nil {
			cancel()
			t.Fatal(err)
		}
		got, waitErr := windows.WaitForSingleObject(quit, 30000)
		_ = windows.CloseHandle(quit)
		if !blocked {
			_ = windows.CloseHandle(desktop)
		}
		err = cmd.Wait()
		cancel()
		if blocked {
			_ = windows.CloseHandle(desktop)
		}
		if got != windows.WAIT_OBJECT_0 || waitErr != nil {
			t.Fatalf("Setup did not request --quit: %x %v", got, waitErr)
		}
		if blocked {
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 1 {
				t.Fatalf("blocked upgrade returned %v", err)
			}
			log, err := os.ReadFile(filepath.Join(root, "Vandra-Setup.log"))
			if err != nil || len(log) == 0 {
				t.Fatalf("missing setup log: %v", err)
			}
		} else if err != nil {
			t.Fatal(err)
		}
		for path, content := range old {
			data, err := os.ReadFile(filepath.Join(dir, path))
			if err != nil || bytes.Equal(data, content) != blocked {
				t.Fatalf("unexpected file after upgrade (blocked=%t): %s, %v", blocked, path, err)
			}
		}
	}
}
