package codex

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeCodex is a codex command running script.
func fakeCodex(t *testing.T, script string) *Agent {
	bin := filepath.Join(t.TempDir(), "codex")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	return &Agent{Command: bin, Home: t.TempDir()}
}

func TestDaemonReportsItsSocketAfterMuchProgress(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("its daemon is a shell script")
	}
	a := fakeCodex(t, `i=0; while [ $i -lt 5000 ]; do echo "progress line $i of starting"; i=$((i+1)); done
echo '{"socketPath":"/run/app.sock"}'
`)
	socket, err := a.startDaemon(context.Background())
	if err != nil || socket != "/run/app.sock" {
		t.Fatalf("got %q, %v", socket, err)
	}
}

func TestDaemonThatFailsToStartSaysWhy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("its daemon is a shell script")
	}
	a := fakeCodex(t, `i=0; while [ $i -lt 5000 ]; do echo "warning $i" >&2; i=$((i+1)); done
echo "error: unknown command" >&2; exit 2
`)
	_, err := a.startDaemon(context.Background())
	if err == nil || !strings.HasSuffix(err.Error(), ": error: unknown command") {
		t.Fatalf("got %v", err)
	}
}

func TestAPrivateNodeRunsItsOwnServerRatherThanTheDaemon(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("its server is a shell script")
	}
	a := fakeCodex(t, `[ "$*" = app-server ] && exec cat
echo "error: start the daemon from a non-elevated terminal" >&2; exit 1
`)
	a.Private = true
	w, err := a.dialLocal(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.close() }()
	if err := w.write(context.Background(), []byte(`{"id":1}`)); err != nil {
		t.Fatal(err)
	}
	if got, err := w.read(context.Background()); err != nil || string(got) != `{"id":1}` {
		t.Fatalf("read %q, %v", got, err)
	}
}
