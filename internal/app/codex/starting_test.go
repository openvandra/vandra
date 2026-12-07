package codex

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A probe giving up while Codex is still starting, as one backfilling its
// state DB from a long history does, leaves that start for the next caller
// rather than killing it and starting another, which never finishes.
func TestAProbeTimeoutKeepsTheServerStarting(t *testing.T) {
	a, s := newServer(t)
	s.initDelay = make(chan struct{})
	var dials atomic.Int32
	dial := a.dial
	a.dial = func(ctx context.Context) (wire, error) {
		dials.Add(1)
		return dial(ctx)
	}
	for range 3 {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		_, err := a.connect(ctx)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("got %v", err)
		}
	}
	close(s.initDelay)
	if _, err := a.connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := dials.Load(); n != 1 {
		t.Fatalf("%d servers started", n)
	}
}

// Closing the agent ends a start still waiting for its handshake.
func TestCloseEndsAServerStarting(t *testing.T) {
	a, s := newServer(t)
	s.initDelay = make(chan struct{})
	t.Cleanup(func() { close(s.initDelay) })
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, _ = a.connect(ctx)
	done := make(chan struct{})
	go func() { a.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close waited on the handshake")
	}
}

// Engine processes share one state directory of Vandra's own, so Codex's
// backfill of it from the home's rollouts runs once, not in each process.
func TestEngineProcessesShareTheirStateDB(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("its server is a shell script")
	}
	out := filepath.Join(t.TempDir(), "out")
	a := fakeCodex(t, `for a; do case $a in sqlite_home=*) d=${a#sqlite_home=}; d=${d#\"}; d=${d%\"};; esac; done
if [ -e "$d/state_5.sqlite" ]; then echo warm >> `+out+`; else echo backfill >> `+out+`; : > "$d/state_5.sqlite"; fi
exec cat
`)
	a.EngineState = filepath.Join(t.TempDir(), "engine")
	for range 2 {
		w, err := a.startEngineProcess()
		if err != nil {
			t.Fatal(err)
		}
		if err := w.write(context.Background(), []byte(`{}`)); err != nil {
			t.Fatal(err)
		}
		if _, err := w.read(context.Background()); err != nil {
			t.Fatal(err)
		}
		_ = w.close()
	}
	b, err := os.ReadFile(out)
	if err != nil || strings.Join(strings.Fields(string(b)), " ") != "backfill warm" {
		t.Fatalf("got %q, %v", b, err)
	}
	if info, err := os.Stat(a.EngineState); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("state directory %v, %v", info, err)
	}
	if entries, _ := os.ReadDir(a.Home); len(entries) != 0 {
		t.Fatalf("state in Codex's home: %v", entries)
	}
}
