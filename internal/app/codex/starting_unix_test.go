//go:build !windows

package codex

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A start giving up while the first engine process fills the state DB
// leaves that one to finish: Codex killed mid-backfill keeps its lease
// for 15 minutes, and every start meanwhile waits 30 s for it.
func TestAStartGivingUpLeavesTheBackfillToFinish(t *testing.T) {
	dir := t.TempDir()
	a := fakeCodex(t, `for a; do case $a in sqlite_home=*) d=${a#sqlite_home=}; d=${d#\"}; d=${d%\"};; esac; done
if [ ! -e "$d/state_5.sqlite" ]; then
  echo $$ >> "$d/backfills"
  while [ ! -e "$d/finish" ]; do sleep 0.05; done
  : > "$d/state_5.sqlite"
fi
read -r line
echo '{"id":1,"result":{"userAgent":"vandra/0.163.0 (test)"}}'
while read -r line; do :; done
`)
	a.EngineState = filepath.Join(dir, "engine")
	t.Cleanup(a.Close)
	// Cancel only once the child is backfilling, regardless of launch latency.
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	first, giveUp := context.WithCancel(ctx)
	defer giveUp()
	done := make(chan error, 1)
	go func() {
		r, err := a.startEngine(first)
		if r != nil {
			r.close()
		}
		done <- err
	}()
	backfills := filepath.Join(a.EngineState, "backfills")
	for {
		if b, _ := os.ReadFile(backfills); len(b) > 0 {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("start returned before backfill: %v", err)
		case <-ctx.Done():
			t.Fatal("backfill did not start")
		case <-time.After(10 * time.Millisecond):
		}
	}
	giveUp()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v", err)
		}
	case <-ctx.Done():
		t.Fatal("start did not return on cancellation")
	}
	if err := os.WriteFile(filepath.Join(a.EngineState, "finish"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := a.startEngine(ctx)
	if err != nil {
		t.Fatal(err)
	}
	r.close()
	if _, err := os.Stat(filepath.Join(a.EngineState, "state_5.sqlite")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(backfills); len(strings.Fields(string(b))) != 1 {
		t.Fatalf("backfilled by %q", b)
	}
}
