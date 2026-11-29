package app

import (
	"fmt"
	"testing"
	"time"
)

// headOf is how many items of session's transcript the Node has indexed,
// without reading it.
func (f *fixture) headOf(session string) uint64 {
	_, n := f.app.transcripts.head(session)
	return n
}

// publishedOf is how many items of session's transcript its readers have
// been told of.
func (f *fixture) publishedOf(session string) int {
	t := f.app.transcripts
	t.mu.Lock()
	x := t.indexes[session]
	t.mu.Unlock()
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.items - len(x.fresh)
}

func (f *fixture) waitHead(session string, want uint64) {
	f.t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for f.headOf(session) != want {
		if time.Now().After(deadline) {
			f.t.Fatalf("head %d, want %d", f.headOf(session), want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestFollowShowsTurnsRunOutsideVandra(t *testing.T) {
	f := newFixture(t)
	create(f)
	ref := SessionRef{ID: sid}
	if err := f.agent.write(ref, "user", "u1", "from a terminal"); err != nil {
		t.Fatal(err)
	}
	// A reader opens the conversation, which follows its file.
	if got := f.items(sid); len(got) != 1 {
		t.Fatalf("items %v", got)
	}
	// Another program, not the Node, goes on with it; the ledger's pass,
	// the fallback, is not asked to run within the wait.
	if err := f.agent.write(ref, "agent", "a1", "answered elsewhere"); err != nil {
		t.Fatal(err)
	}
	f.waitHead(sid, 2)
	if err := f.agent.write(ref, "agent", "a2", "and again"); err != nil {
		t.Fatal(err)
	}
	f.waitHead(sid, 3)
}

func TestFollowLeavesARunningTurnToTellItsReaders(t *testing.T) {
	f := newFixture(t)
	create(f)
	ref := SessionRef{ID: sid}
	if err := f.agent.write(ref, "user", "u1", "hello"); err != nil {
		t.Fatal(err)
	}
	f.items(sid)
	// Watching may report the write made before it; let that settle, so
	// the turn starts after any read it caused.
	time.Sleep(4 * followDelay)
	told := f.publishedOf(sid)
	f.app.mu.Lock()
	f.app.active[sid] = &turn{}
	f.app.mu.Unlock()
	if err := f.agent.write(ref, "agent", "a1", "streamed by the turn"); err != nil {
		t.Fatal(err)
	}
	f.app.follow(f.ctx, sid)
	time.Sleep(4 * followDelay)
	// Indexing it, as warming at start may, tells no one.
	if n := f.publishedOf(sid); n != told {
		t.Fatalf("followed a running turn's file: told of %d, was %d", n, told)
	}
	f.app.mu.Lock()
	delete(f.app.active, sid)
	f.app.mu.Unlock()
	f.app.follow(f.ctx, sid)
	if n := f.publishedOf(sid); n != 2 {
		t.Fatalf("told of %d after the turn", n)
	}
}

func TestFollowerReleasesWatchesWithTheirIndex(t *testing.T) {
	f := newFixture(t)
	create(f)
	f.items(sid)
	if got := f.app.follower.all(); len(got) != 1 || got[0] != sid {
		t.Fatalf("followed %v", got)
	}
	f.app.transcripts.forget(sid)
	if got := f.app.follower.all(); len(got) != 0 {
		t.Fatalf("still followed %v", got)
	}
	f.app.follower.mu.Lock()
	n := len(f.app.follower.paths)
	f.app.follower.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d paths still wanted", n)
	}
}

func TestFollowsAreBoundedByTheIndexes(t *testing.T) {
	tr := newTranscripts(sessionsOf(listAgent{dir: t.TempDir()}), embedded, newFollower())
	for i := range maxIndexed + 10 {
		if _, err := tr.index(t.Context(), fmt.Sprintf("s%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(tr.follower.all()); n != maxIndexed {
		t.Fatalf("%d followed, want %d", n, maxIndexed)
	}
}

func TestLedgerPassAsksForHistoryOnceConversationsGrow(t *testing.T) {
	f := newLedgerFixture(t)
	<-f.app.refresh // the startup listing
	asked := func() bool {
		select {
		case <-f.app.refresh:
			return true
		default:
			return false
		}
	}
	f.write("one", meterLine{At: 1, Model: "m"})
	f.pass()
	if asked() {
		t.Fatal("first pass asked again for the history listed at startup")
	}
	f.pass()
	if asked() {
		t.Fatal("asked with nothing new")
	}
	f.write("two", meterLine{At: 2, Model: "m"})
	f.pass()
	if !asked() {
		t.Fatal("a conversation begun elsewhere did not ask for history")
	}
	f.write("two.sub", meterLine{At: 3, Model: "m"})
	f.pass()
	if asked() {
		t.Fatal("a subagent's file asked for history")
	}
}
