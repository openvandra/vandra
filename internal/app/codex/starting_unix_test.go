//go:build !windows

package codex

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A start giving up while the first engine process fills the state DB
// leaves that one to finish: Codex killed mid-backfill keeps its lease
// for 15 minutes, and every start meanwhile waits 30 s for it.
func TestAStartGivingUpLeavesTheBackfillToFinish(t *testing.T) {
	dir := t.TempDir()
	a := fakeCodex(t, `for a; do case $a in sqlite_home=*) d=${a#sqlite_home=}; d=${d#\"}; d=${d%\"};; esac; done
if [ ! -e "$d/state_5.sqlite" ]; then echo $$ >> `+dir+`/backfills; sleep 1; : > "$d/state_5.sqlite"; fi
read -r line
echo '{"id":1,"result":{"userAgent":"vandra/0.163.0 (test)"}}'
while read -r line; do :; done
`)
	a.EngineState = filepath.Join(dir, "engine")
	t.Cleanup(a.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	_, err := a.startEngine(ctx)
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v", err)
	}
	var pid int
	for deadline := time.Now().Add(5 * time.Second); pid == 0 && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		b, _ := os.ReadFile(filepath.Join(dir, "backfills"))
		pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
	}
	if pid == 0 || syscall.Kill(pid, 0) != nil {
		t.Fatal("the backfilling process was ended")
	}
	r, err := a.startEngine(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	r.close()
	if b, _ := os.ReadFile(filepath.Join(dir, "backfills")); len(strings.Fields(string(b))) != 1 {
		t.Fatalf("backfilled by %q", b)
	}
}
