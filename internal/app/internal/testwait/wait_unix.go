//go:build !windows

// Package testwait supplies bounded shell waits for tests that launch
// commands in their own process groups.
package testwait

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Shell records each group before waiting. The owner check and iteration
// limit also work when a test timeout or SIGKILL bypasses Cleanup.
func Shell(t *testing.T, finish string) (string, func() []int) {
	t.Helper()
	dir := t.TempDir()
	groups := func() []int {
		files, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		var ids []int
		for _, file := range files {
			id, err := strconv.Atoi(file.Name())
			if err != nil || id <= 1 {
				t.Fatalf("invalid wait group %q", file.Name())
			}
			ids = append(ids, id)
		}
		return ids
	}
	t.Cleanup(func() {
		ids := groups()
		for _, id := range ids {
			if err := syscall.Kill(-id, syscall.SIGKILL); err != nil && err != syscall.ESRCH {
				t.Errorf("kill wait group %d: %v", id, err)
			}
		}
		CheckGone(t, ids)
	})
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
	return fmt.Sprintf(`: > %s/$$ || exit 1
left=300
while [ ! -e %s ]; do
  kill -0 %d 2>/dev/null && [ "$left" -gt 0 ] || exit 1
  left=$((left-1))
  sleep 0.05 || exit 1
done
`, quote(dir), quote(finish), os.Getpid()), groups
}

func CheckGone(t *testing.T, ids []int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for _, id := range ids {
		for syscall.Kill(-id, 0) != syscall.ESRCH {
			if time.Now().After(deadline) {
				t.Errorf("wait process group %d survived", id)
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}
