package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// Files shown by reference are hashed only when asked for, at most
// maxPreparing at once, a file asked for under two names once; one
// changed since it was shown is refused; and a Node stopped while one is
// hashed leaves it failed, to be asked for again.
func TestShownFilesArePreparedOnlyWhenAskedAndBounded(t *testing.T) {
	hashesFiles(t)
	uploads := t.TempDir()
	f, _ := newMessagingFixture(t, func(a *App) { a.Uploads = uploads })
	release := make(chan struct{})
	var started atomic.Int32
	f.app.prep.hold = func(ctx context.Context) {
		started.Add(1)
		select {
		case <-release:
		case <-ctx.Done():
		}
	}
	dir := f.session(sidA).GetCwd()
	// Sparse, past the size copied.
	for _, name := range []string{"a.bin", "b.bin", "c.bin", "d.bin"} {
		file, err := os.Create(filepath.Join(dir, name))
		if err != nil || file.Truncate(maxUploads/4+1) != nil || file.Close() != nil {
			t.Fatal("no file")
		}
	}
	got := f.call(sidA, "show_files", map[string]any{"paths": []string{"a.bin", "b.bin", "c.bin", "a.bin", "d.bin"}})
	shown, _ := got["shown"].([]any)
	if len(shown) != 5 {
		t.Fatalf("shown: %v", got)
	}
	blob := func(i int) string { return shown[i].(map[string]any)["blob"].(string) }
	hashed, _ := os.ReadDir(filepath.Join(uploads, "refs", "hashes"))
	if started.Load() != 0 || len(f.rows(prepares)) != 0 || len(hashed) != 0 {
		t.Fatal("a file was hashed before it was asked for")
	}
	if r, _, err := (imageBlobs{f.app}).OpenBlob(f.ctx, keywire.Peer{}, blob(0), nil); r != nil || rejected(err) != "unprepared" {
		t.Fatalf("read before it was prepared: %v", err)
	}
	// Changed since it was shown.
	if err := os.WriteFile(filepath.Join(dir, "d.bin"), []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, i := range []int{0, 1, 2, 3, 4, 0} {
		f.must("shown.prepare", &apppb.PrepareShown{Blob: blob(i)})
	}
	f.reject("invalid", "shown.prepare", &apppb.PrepareShown{Blob: "image/" + sidA + "/elsewhere"})
	f.reject("not_found", "shown.prepare", &apppb.PrepareShown{Blob: blob(0)[:len(blob(0))-1] + "9"})
	f.waitPrepares(map[int]apppb.PreparePhase{
		0: apppb.PreparePhase_PREPARE_PHASE_HASHING, 1: apppb.PreparePhase_PREPARE_PHASE_HASHING,
		2: apppb.PreparePhase_PREPARE_PHASE_QUEUED, 3: apppb.PreparePhase_PREPARE_PHASE_HASHING,
		4: apppb.PreparePhase_PREPARE_PHASE_QUEUED,
	}, blob)
	// A file shows as hashing just before its hashing starts.
	f.eventually("files hashed at once", func() bool { return started.Load() >= maxPreparing })
	if n := started.Load(); n != maxPreparing {
		t.Fatalf("%d files hashed at once", n)
	}

	// Stopped while hashing, then started again: failed, and asked again,
	// hashed.
	f.stop()
	f.app = New(f.offered)
	f.app.Uploads = uploads
	f.srv = openState(f.app, f.store)
	f.start()
	f.waitPrepares(map[int]apppb.PreparePhase{
		0: apppb.PreparePhase_PREPARE_PHASE_FAILED, 2: apppb.PreparePhase_PREPARE_PHASE_FAILED,
	}, blob)
	for i := range 5 {
		f.must("shown.prepare", &apppb.PrepareShown{Blob: blob(i)})
	}
	ready := apppb.PreparePhase_PREPARE_PHASE_READY
	f.waitPrepares(map[int]apppb.PreparePhase{0: ready, 1: ready, 2: ready, 3: ready, 4: apppb.PreparePhase_PREPARE_PHASE_CHANGED}, blob)
	r, ok, err := (imageBlobs{f.app}).OpenBlob(f.ctx, keywire.Peer{}, blob(3), nil)
	if err != nil || !ok || r.Size() != maxUploads/4+1 {
		t.Fatalf("open: %v, %v", ok, err)
	}
	if _, err := r.ReadAt(make([]byte, blobChunk), 0); err != nil {
		t.Fatal(err)
	}
	_ = r.Close()
	if r, _, err := (imageBlobs{f.app}).OpenBlob(f.ctx, keywire.Peer{}, blob(4), nil); r != nil || rejected(err) != "gone" {
		t.Fatalf("a changed file reads: %v", err)
	}
}

// waitPrepares waits for the shown files' rows in prepares to stand as
// want says, by their index among those shown.
func (f *fixture) waitPrepares(want map[int]apppb.PreparePhase, blob func(int) string) {
	f.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		rows := f.rows(prepares)
		diff := ""
		for i, phase := range want {
			m := &apppb.ShownPrepare{}
			if err := proto.Unmarshal(rows[blob(i)], m); err != nil || m.GetPhase() != phase {
				diff += fmt.Sprintf(" %d: %v, want %v;", i, m.GetPhase(), phase)
			}
		}
		if diff == "" {
			return
		}
		if time.Now().After(deadline) {
			f.t.Fatalf("prepares:%s", diff)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// showSparse shows files of the given names in session A, each sparse and
// past the size copied, returning the blob name of the n-th.
func (f *fixture) showSparse(names ...string) func(int) string {
	f.t.Helper()
	dir := f.session(sidA).GetCwd()
	for _, name := range names {
		file, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil || file.Truncate(maxUploads/4+1) != nil || file.Close() != nil {
			f.t.Fatal("no file")
		}
	}
	got := f.call(sidA, "show_files", map[string]any{"paths": names})
	shown, _ := got["shown"].([]any)
	if len(shown) != len(names) {
		f.t.Fatalf("shown: %v", got)
	}
	return func(i int) string { return shown[i].(map[string]any)["blob"].(string) }
}

// Rows past the bound let go of the oldest ended first, never one yet to
// end: a file asked for again keeps its row, and its prepare ends where
// the client sees it.
func TestARetryIsNotLetGoOfAsRowsAreTrimmed(t *testing.T) {
	hashesFiles(t)
	// Restored once the Node has stopped: cleanups run last first.
	t.Cleanup(func(n int) func() { return func() { maxPrepareRows = n } }(maxPrepareRows))
	maxPrepareRows = 2
	f, _ := newMessagingFixture(t, func(a *App) { a.Uploads = t.TempDir() })
	blob := f.showSparse("c.bin", "a.bin", "b.bin")
	// c.bin changed since it was shown: its prepare ends as changed.
	if err := os.WriteFile(filepath.Join(f.session(sidA).GetCwd(), "c.bin"), []byte("other"), 0o600); err != nil {
		t.Fatal(err)
	}
	changed, ready := apppb.PreparePhase_PREPARE_PHASE_CHANGED, apppb.PreparePhase_PREPARE_PHASE_READY
	f.must("shown.prepare", &apppb.PrepareShown{Blob: blob(0)})
	f.waitPrepares(map[int]apppb.PreparePhase{0: changed}, blob)
	f.must("shown.prepare", &apppb.PrepareShown{Blob: blob(1)})
	f.waitPrepares(map[int]apppb.PreparePhase{1: ready}, blob)

	// c.bin's, the oldest ended, is asked for again, then a third row
	// passes the bound: a.bin's goes, not c.bin's.
	first := f.prepareVersion(blob(0))
	f.must("shown.prepare", &apppb.PrepareShown{Blob: blob(0)})
	f.must("shown.prepare", &apppb.PrepareShown{Blob: blob(2)})
	f.waitPrepares(map[int]apppb.PreparePhase{0: changed}, blob)
	if f.prepareVersion(blob(0)) <= first {
		t.Fatal("the retry ended unseen")
	}
}

// Rows are bounded as they are written: those of files hashed already
// let go of the oldest ended, a file is asked for under at most
// maxPrepareJoined names at once, and no name is two.
func TestPrepareRowsAreBounded(t *testing.T) {
	hashesFiles(t)
	t.Cleanup(func(rows, joined int) func() {
		return func() { maxPrepareRows, maxPrepareJoined = rows, joined }
	}(maxPrepareRows, maxPrepareJoined))
	maxPrepareRows, maxPrepareJoined = 4, 3
	release := make(chan struct{})
	f, _ := newMessagingFixture(t, func(a *App) {
		a.Uploads = t.TempDir()
		a.prep.hold = func(ctx context.Context) {
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
	})
	names := []string{"y.bin", "y.bin", "y.bin", "y.bin", "y.bin", "y.bin", "y.bin", "y.bin"}
	blob := f.showSparse(names...)
	alias := blob(1)[:len(blob(1))-1] + "01"
	f.reject("invalid", "shown.prepare", &apppb.PrepareShown{Blob: alias})

	// One file, four names asked for while it is hashed: three join.
	for i := range 3 {
		f.must("shown.prepare", &apppb.PrepareShown{Blob: blob(i)})
	}
	f.reject("busy", "shown.prepare", &apppb.PrepareShown{Blob: blob(3)})
	hashing := apppb.PreparePhase_PREPARE_PHASE_HASHING
	f.waitPrepares(map[int]apppb.PreparePhase{0: hashing, 1: hashing, 2: hashing}, blob)
	close(release)
	ready := apppb.PreparePhase_PREPARE_PHASE_READY
	f.waitPrepares(map[int]apppb.PreparePhase{0: ready, 1: ready, 2: ready}, blob)

	// Hashed, each name more is ready at once, the oldest let go of.
	for i := 3; i < len(names); i++ {
		f.must("shown.prepare", &apppb.PrepareShown{Blob: blob(i)})
		if n := len(f.rows(prepares)); n > maxPrepareRows {
			t.Fatalf("%d rows", n)
		}
	}
	f.waitPrepares(map[int]apppb.PreparePhase{7: ready, 6: ready, 5: ready, 4: ready}, blob)
	if rows := f.rows(prepares); len(rows) != maxPrepareRows || rows[alias] != nil {
		t.Fatalf("rows: %d", len(rows))
	}
}

// prepareVersion is the version of blob's row in prepares, 0 if none.
func (f *fixture) prepareVersion(blob string) uint64 {
	f.t.Helper()
	page, err := f.srv.Read(f.ctx, prepares, 0, 1000, 1<<20)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, r := range page.Rows {
		if r.ID == blob && !r.Deleted {
			return r.Version
		}
	}
	return 0
}

// hashesFiles gives the fixtures of a test that hashes files of hundreds
// of MiB longer to run, with other packages' tests alongside.
func hashesFiles(t *testing.T) {
	was := fixtureLife
	fixtureLife = 30 * time.Second
	t.Cleanup(func() { fixtureLife = was })
}

// The queue holds maxPrepareWaiting rows however commands and the
// scheduler's passes fall: each command counts the rows queued as
// committed, in its own transaction.
func TestThePrepareQueueHoldsItsBoundAsCommandsInterleave(t *testing.T) {
	hashesFiles(t)
	t.Cleanup(func(n int) func() { return func() { maxPrepareWaiting = n } }(maxPrepareWaiting))
	maxPrepareWaiting = 2
	f, _ := newMessagingFixture(t, func(a *App) {
		a.Uploads = t.TempDir()
		a.prep.hold = func(ctx context.Context) { <-ctx.Done() }
	})
	blob := f.showSparse("a.bin", "b.bin", "c.bin", "d.bin", "e.bin", "f.bin", "g.bin", "h.bin")
	hashing, queued := apppb.PreparePhase_PREPARE_PHASE_HASHING, apppb.PreparePhase_PREPARE_PHASE_QUEUED
	f.must("shown.prepare", &apppb.PrepareShown{Blob: blob(0)})
	f.must("shown.prepare", &apppb.PrepareShown{Blob: blob(1)})
	f.waitPrepares(map[int]apppb.PreparePhase{0: hashing, 1: hashing}, blob)

	// A scheduler's pass between each command, then one more than the
	// queue holds.
	for i := 2; i < 4; i++ {
		f.must("shown.prepare", &apppb.PrepareShown{Blob: blob(i)})
		if err := f.app.schedulePrepares(f.ctx); err != nil {
			t.Fatal(err)
		}
	}
	f.reject("busy", "shown.prepare", &apppb.PrepareShown{Blob: blob(4)})

	// Commands at once with passes alongside: none more is queued.
	errs := make(chan error, 3)
	for i := 5; i < 8; i++ {
		go func() { errs <- f.do("shown.prepare", &apppb.PrepareShown{Blob: blob(i)}) }()
		go func() { _ = f.app.schedulePrepares(f.ctx) }()
	}
	for range 3 {
		if err := <-errs; rejected(err) != "busy" {
			t.Fatalf("queued past the bound: %v", err)
		}
	}
	f.waitPrepares(map[int]apppb.PreparePhase{2: queued, 3: queued}, blob)
	n := 0
	for _, data := range f.rows(prepares) {
		m := &apppb.ShownPrepare{}
		if proto.Unmarshal(data, m) == nil && m.GetPhase() == queued {
			n++
		}
	}
	if n != maxPrepareWaiting {
		t.Fatalf("%d queued", n)
	}
}

// The scheduler writes nothing while there is nothing to do: not on a
// Node with no prepares, nor while every hashing slot is taken and the
// rest wait. A write would be a commit, waking it again.
func TestPreparesAreStillWhileNothingCanStart(t *testing.T) {
	hashesFiles(t)
	f, _ := newMessagingFixture(t, func(a *App) {
		a.Uploads = t.TempDir()
		a.prep.hold = func(ctx context.Context) { <-ctx.Done() }
	})
	still := func(what string) {
		t.Helper()
		before := f.indexVersion()
		time.Sleep(300 * time.Millisecond)
		if after := f.indexVersion(); after != before {
			t.Fatalf("%s: the index went from version %d to %d", what, before, after)
		}
	}
	still("idle")
	blob := f.showSparse("a.bin", "b.bin", "c.bin")
	for i := range 3 {
		f.must("shown.prepare", &apppb.PrepareShown{Blob: blob(i)})
	}
	hashing, queued := apppb.PreparePhase_PREPARE_PHASE_HASHING, apppb.PreparePhase_PREPARE_PHASE_QUEUED
	f.waitPrepares(map[int]apppb.PreparePhase{0: hashing, 1: hashing, 2: queued}, blob)
	still("slots taken")
}

// indexVersion is the version of the prepares index, 0 if it has none.
func (f *fixture) indexVersion() uint64 {
	f.t.Helper()
	page, err := f.srv.Read(f.ctx, prepareIndex, 0, 10, 1<<20)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, r := range page.Rows {
		if r.ID == indexRow {
			return r.Version
		}
	}
	return 0
}
