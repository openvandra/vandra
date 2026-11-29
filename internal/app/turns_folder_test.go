package app

import (
	"os"
	"strings"
	"testing"
)

// A conversation whose folder was moved or renamed fails its turn saying
// so, before its agent starts, rather than as if the agent were missing.
func TestATurnInAFolderGoneSaysSo(t *testing.T) {
	f, c := newMessagingFixture(t)
	dir := f.session(sidA).GetCwd()
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	f.send(sidA, "hello")
	f.waitIdle(sidA)
	if got := f.lastTurn(sidA); !strings.HasPrefix(got, "TURN_STATUS_FAILED") || !strings.Contains(got, dir+" is gone") {
		t.Fatalf("the turn ended %q", got)
	}
	if n := c.n.Load(); n != 0 {
		t.Fatalf("the agent ran %d turns", n)
	}
}
