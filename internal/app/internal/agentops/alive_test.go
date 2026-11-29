//go:build !windows

package agentops

import (
	"strconv"
	"syscall"
	"testing"
	"time"
)

// alive says process pid still runs, waiting a while for it to end.
func alive(t *testing.T, pid string) bool {
	t.Helper()
	n, err := strconv.Atoi(pid)
	if err != nil {
		t.Fatal(err)
	}
	for range 200 {
		if syscall.Kill(n, 0) != nil {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
	return true
}
