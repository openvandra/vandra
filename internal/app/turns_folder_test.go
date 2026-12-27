package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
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

func TestFolderFailureReplyAndServiceRetry(t *testing.T) {
	f, c := newRetryFixture(t, time.Millisecond)
	dir := filepath.Join(f.session(sidB).Cwd, "private-503")
	if err := f.srv.Update(f.ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, sidB)
		if err != nil {
			return err
		}
		s.Cwd = dir
		return saveSession(tx, s)
	}); err != nil {
		t.Fatal(err)
	}
	got := f.askB("question", 4)
	why, _ := got["error"].(string)
	if got["status"] != "failed" || strings.Contains(why, dir) || !strings.Contains(why, "the session folder was unavailable") {
		t.Errorf("unexpected folder failure receipt: %q", why)
	}
	if s := f.session(sidB); !strings.Contains(s.LastTurn.GetError(), dir) || s.Retry != nil || len(f.items(sidB)) != 0 {
		t.Fatal("expected a detailed local error without dispatch or retry")
	}

	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	got = f.askB("fail once", 4)
	reply, _ := got["reply"].(string)
	if got["status"] != "replied" || !strings.Contains(reply, "503 Service Unavailable") || !c.failedOnce.Load() || f.session(sidB).Turns != 3 {
		t.Fatalf("real service failure was not retried once: %v", got)
	}
}
