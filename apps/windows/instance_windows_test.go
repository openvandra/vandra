package main

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"testing"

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
