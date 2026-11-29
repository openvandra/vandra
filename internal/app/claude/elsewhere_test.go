//go:build darwin || linux

package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	nativeA = "aaaaaaaa-0000-4000-8000-000000000001"
	nativeB = "aaaaaaaa-0000-4000-8000-000000000002"
	nativeC = "aaaaaaaa-0000-4000-8000-000000000003"
	nativeD = "aaaaaaaa-0000-4000-8000-000000000004"
)

// detached starts a process whose parent is not this one, as a process
// started outside Vandra is, and returns its pid.
func detached(t *testing.T) int {
	t.Helper()
	out, err := exec.Command("sh", "-c", "sleep 30 >/dev/null 2>&1 & echo $!").Output()
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = exec.Command("kill", "-9", strconv.Itoa(pid)).Run() })
	// Its parent shell has to have ended for it to be on its own.
	for p, ok := processInfo(pid); ok && p.parent == "sh"; p, ok = processInfo(pid) {
		time.Sleep(10 * time.Millisecond)
	}
	return pid
}

func list(t *testing.T, dir, file string, pid int, native, status, entry string, start time.Time) {
	t.Helper()
	b, _ := json.Marshal(map[string]any{
		"pid": pid, "sessionId": native, "status": status, "entrypoint": entry,
		"procStart": start.UTC().Format(procStartLayout),
	})
	if err := os.WriteFile(filepath.Join(dir, file), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestElsewhereListsOnlyProcessesOutsideVandraAndTakesThemOver(t *testing.T) {
	dir := t.TempDir()
	a := &Agent{Sessions: dir}
	outside := detached(t)
	p, _ := processInfo(outside)
	list(t, dir, fmt.Sprintf("%d.json", outside), outside, nativeA, "busy", "cli", p.start)

	// One this process started, as a Node's own Claude Code is.
	own := exec.Command("sleep", "30")
	if err := own.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = own.Process.Kill(); _ = own.Wait() })
	q, _ := processInfo(own.Process.Pid)
	list(t, dir, "own.json", own.Process.Pid, nativeB, "idle", "sdk-cli", q.start)
	// One that has ended, and one whose pid another process has now.
	list(t, dir, "ended.json", 1<<22+7, nativeC, "idle", "cli", p.start)
	list(t, dir, "reused.json", outside, nativeD, "idle", "cli", p.start.Add(-time.Hour))
	// Files beside the entries are not read.
	list(t, dir, "x.key", outside, nativeD, "idle", "cli", p.start)

	got, err := a.Elsewhere(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Native != nativeA || !got[0].Busy || !got[0].Terminal {
		t.Fatalf("elsewhere %+v", got)
	}

	if err := a.TakeOver(context.Background(), nativeA); err != nil {
		t.Fatal(err)
	}
	if r, ok := processInfo(outside); ok && r.start.Equal(p.start) {
		t.Fatal("process taken over still runs")
	}
	if got, _ := a.Elsewhere(context.Background()); len(got) != 0 {
		t.Fatalf("still elsewhere %+v", got)
	}
}
