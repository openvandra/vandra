package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestSecondLaunchDoesNotBlockRelaunch(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	name := fmt.Sprintf(`Local\Vandra.Test.%d`, os.Getpid())
	old, err := windows.CreateMutex(nil, false, utf16(name))
	if err != nil {
		t.Fatal(err)
	}
	_, err = claimInstance(name)
	if !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		t.Fatalf("second launch got %v", err)
	}
	// The second launch is waiting for the old window to respond while
	// the original app closes its handle and starts the replacement.
	if err := windows.CloseHandle(old); err != nil {
		t.Fatal(err)
	}
	next, err := claimInstance(name)
	if err != nil {
		t.Fatalf("replacement could not start: %v", err)
	}
	_ = windows.ReleaseMutex(next)
	_ = windows.CloseHandle(next)
}

func TestSetupWaitsForBundledNode(t *testing.T) {
	if os.Getenv("VANDRA_TEST_NODE_HOLD") == "1" {
		_, _ = io.Copy(io.Discard, os.Stdin)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	name := fmt.Sprintf(`Local\Vandra.Test.Node.%d`, os.Getpid())
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSetupWaitsForBundledNode$")
	cmd.Env = append(os.Environ(), "VANDRA_TEST_NODE_HOLD=1")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if err := guardSetup(cmd.Process, name); err != nil {
		t.Error(err)
	}
	// Only the child can hold this guard once the desktop app exits.
	guard, err := windows.OpenMutex(windows.SYNCHRONIZE, false, utf16(name))
	if err != nil {
		t.Errorf("setup could start while the old Node was running: %v", err)
	} else {
		_ = windows.CloseHandle(guard)
	}
	_ = in.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	guard, err = windows.OpenMutex(windows.SYNCHRONIZE, false, utf16(name))
	if err == nil {
		_ = windows.CloseHandle(guard)
	}
	if !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		t.Fatalf("setup remained blocked after Node exit: %v", err)
	}
}

func TestGuardFailureStopsNodeBeforeReleasingApp(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestSetupWaitsForBundledNode$")
	cmd.Env = append(os.Environ(), "VANDRA_TEST_NODE_HOLD=1")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	err = protectNode(cmd, in, func(*os.Process, string) error { return windows.ERROR_ACCESS_DENIED })
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) || cmd.ProcessState == nil {
		t.Fatalf("guard failure %v returned with a live child", err)
	}
}
