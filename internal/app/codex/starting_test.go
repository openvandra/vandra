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

// Engine processes starting together on a new Exit, a probe and a run,
// take turns creating the state DB, which two Codex processes creating it
// at once fail one of.
func TestEngineStartsTakeTurnsCreatingTheStateDB(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("its server is a shell script")
	}
	a := fakeCodex(t, `for a; do case $a in sqlite_home=*) d=${a#sqlite_home=}; d=${d#\"}; d=${d%\"};; esac; done
if [ ! -e "$d/state_5.sqlite" ]; then
	mkdir "$d/creating" 2>/dev/null || { echo "failed to initialize sqlite state runtime" >&2; exit 1; }
	sleep 0.3; : > "$d/state_5.sqlite"; rmdir "$d/creating"
fi
read -r line
echo '{"id":1,"result":{"userAgent":"vandra/0.163.0 (test)"}}'
while read -r line; do :; done
`)
	a.EngineState = filepath.Join(t.TempDir(), "engine")
	errs := make(chan error, 3)
	for range 3 {
		go func() {
			r, err := a.startEngine(context.Background())
			if err == nil {
				r.close()
			}
			errs <- err
		}()
	}
	for range 3 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
}

func TestEngineScratchAndStderr(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	inherited := t.TempDir()
	t.Setenv("TMPDIR", inherited)
	a := fakeCodex(t, `echo synthetic-private >&2
touch "$TMPDIR/scratch" || exit 2
echo "$TMPDIR"
read line
`)
	a.EngineState = filepath.Join(t.TempDir(), "engine")
	w, err := a.startEngineProcess()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.close() }()
	b, err := w.read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	dir := string(b)
	if filepath.Dir(dir) != a.EngineState || os.TempDir() != inherited {
		t.Fatal("temporary directory escaped")
	}
	if _, err = os.Stat(filepath.Join(dir, "scratch")); err != nil {
		t.Fatal(err)
	}
	if err = w.write(t.Context(), []byte("end")); err != nil {
		t.Fatal(err)
	}
	if _, err = w.read(t.Context()); err == nil || strings.Contains(err.Error(), "synthetic-private") {
		t.Fatal("leaked stderr")
	}
	<-w.done
	if _, err = os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("scratch retained")
	}
}

func TestEngineSweepsScratchOnlyBeforeFirstUse(t *testing.T) {
	for _, order := range [][2]string{{bridgePrefix, enginePrefix}, {enginePrefix, bridgePrefix}} {
		t.Run(order[0], func(t *testing.T) {
			a := &Agent{EngineState: t.TempDir()}
			for _, name := range []string{"vandra-codex-engine-old", "vandra-bridge-old", "keep"} {
				if err := os.Mkdir(filepath.Join(a.EngineState, name), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			first, err := a.engineScratch(order[0])
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"vandra-codex-engine-old", "vandra-bridge-old"} {
				if _, err := os.Stat(filepath.Join(a.EngineState, name)); !os.IsNotExist(err) {
					t.Fatalf("stale scratch %s: %v", name, err)
				}
			}
			if _, err := a.engineScratch(order[1]); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{first, filepath.Join(a.EngineState, "keep")} {
				if _, err := os.Stat(path); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
