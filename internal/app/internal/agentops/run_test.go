//go:build !windows

package agentops

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func failure(t *testing.T, err error) string {
	t.Helper()
	var f *Failure
	if !errors.As(err, &f) {
		t.Fatalf("not a failure: %v", err)
	}
	return f.Code
}

func TestInstallerOutputComesWithoutTerminalControls(t *testing.T) {
	var out bytes.Buffer
	err := run(context.Background(), Spec{Argv: []string{"/bin/sh", "-c", `printf '\033[32madded\033[0m 1 package\r\n\033]0;title\00750%%\r100%%\n'`}, Dir: t.TempDir()}, &out, time.Minute, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "added 1 package\n50%\n100%\n" {
		t.Fatalf("output %q", got)
	}
}

// A vendor's installer that asks on /dev/tty would wait for an answer
// forever under a Node started from a terminal.
func TestInstallerHasNoTerminalToAskOn(t *testing.T) {
	var out bytes.Buffer
	err := run(context.Background(), Spec{Argv: []string{"/bin/sh", "-c", `if ( : <>/dev/tty ) 2>/dev/null; then echo tty; else echo none; fi`}, Dir: t.TempDir()}, &out, time.Minute, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "none\n" {
		t.Fatalf("output %q", got)
	}
}

func TestInstallerRunsWithTheEnvironmentGivenAlone(t *testing.T) {
	t.Setenv("VANDRA_TEST_SECRET", "x")
	var out bytes.Buffer
	if err := run(context.Background(), Spec{Argv: []string{"/bin/sh", "-c", `echo "[$VANDRA_TEST_SECRET][$GIVEN]"`}, Env: []string{"GIVEN=y"}, Dir: t.TempDir()}, &out, time.Minute, time.Second); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "[][y]\n" {
		t.Fatalf("output %q", got)
	}
}

func TestStoppedInstallerEndsWithItsChildren(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		// The child ignores the stop signal: only the kill ends it.
		done <- run(ctx, Spec{Argv: []string{"/bin/sh", "-c", `sh -c 'trap "" TERM; echo $$ > child; sleep 60' & wait`}, Dir: dir}, &bytes.Buffer{}, time.Minute, 200*time.Millisecond)
	}()
	for {
		if b, err := os.ReadFile(pidFile); err == nil && len(b) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if code := failure(t, err); code != "canceled" {
			t.Fatalf("stopped installer failed as %s", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a stopped installer kept running")
	}
	b, _ := os.ReadFile(pidFile)
	if alive(t, string(bytes.TrimSpace(b))) {
		t.Fatal("an installer's child outlived it")
	}
}

func TestInstallerTimesOut(t *testing.T) {
	err := run(context.Background(), Spec{Argv: []string{"/bin/sh", "-c", "sleep 60"}, Dir: t.TempDir()}, &bytes.Buffer{}, 100*time.Millisecond, 100*time.Millisecond)
	if code := failure(t, err); code != "timeout" {
		t.Fatalf("failed as %s", code)
	}
	if code := failure(t, run(context.Background(), Spec{Argv: []string{"/bin/sh", "-c", "exit 3"}, Dir: t.TempDir()}, &bytes.Buffer{}, time.Minute, time.Second)); code != "exited" {
		t.Fatalf("a failing installer failed as %s", code)
	}
	if code := failure(t, run(context.Background(), Spec{Argv: []string{filepath.Join(t.TempDir(), "none")}, Dir: t.TempDir()}, &bytes.Buffer{}, time.Minute, time.Second)); code != "not_found" {
		t.Fatalf("a missing installer failed as %s", code)
	}
}
