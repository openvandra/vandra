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
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// Files shown by reference are hashed only when asked for, at most
// maxPreparing at once, a file asked for under two names once; one
// changed since it was shown is refused; and a Node stopped while one is
// hashed leaves it failed, to be asked for again.
func TestShownFilesArePreparedOnlyWhenAskedAndBounded(t *testing.T) {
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
	hashed, _ := os.ReadDir(filepath.Join(uploads, "hashes"))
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
	if data := readBlob(t, f, blob(3)); len(data) != maxUploads/4+1 {
		t.Fatalf("read %d bytes", len(data))
	}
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
