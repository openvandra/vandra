package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// synthetic is a file of size bytes, made a chunk at a time: its chunk
// i, its hash list and the hex SHA-256 of all of it.
type synthetic struct {
	size   uint64
	hashes [][32]byte
	id     string
}

func (s synthetic) chunk(i uint64, buf []byte) []byte {
	start := i * uint64(blobChunk)
	p := buf[:min(uint64(blobChunk), s.size-start)]
	for j := range p {
		p[j] = byte(start+uint64(j)) ^ byte(i*7)
	}
	return p
}

func newSynthetic(size uint64) synthetic {
	s := synthetic{size: size}
	buf := make([]byte, blobChunk)
	whole := sha256.New()
	for i := uint64(0); i*uint64(blobChunk) < size; i++ {
		p := s.chunk(i, buf)
		whole.Write(p)
		s.hashes = append(s.hashes, sha256.Sum256(p))
	}
	s.id = hex.EncodeToString(whole.Sum(nil))
	return s
}

// send writes s's chunks from the upload's Held up to before, as the
// State does, into a buffer reused for each.
func (s synthetic) send(t *testing.T, up *upload, before uint64) {
	t.Helper()
	buf := make([]byte, blobChunk)
	for i := up.Held() / uint64(blobChunk); i*uint64(blobChunk) < min(before, s.size); i++ {
		if err := up.WriteChunk(context.Background(), i, s.chunk(i, buf)); err != nil {
			t.Fatal(err)
		}
	}
}

func (s synthetic) digest() [32]byte { return state.BlobDigest(s.hashes) }

func roomy(string) (uint64, error) { return 1 << 50, nil }

func newUploads(t *testing.T, limit int64) uploads {
	return uploads{dir: t.TempDir(), limit: limit, use: &storeUse{inbound: inbound{free: roomy}}}
}

// A file far larger than the old bound, and than the store's budget, is
// written to disk a chunk at a time, never held whole, and kept.
func TestALargeUploadIsNeverHeldWhole(t *testing.T) {
	s := newSynthetic(96<<20 + 4321)
	u := newUploads(t, 16<<20)
	var name string
	allocated := allocatedBy(t, func() {
		up, err := u.begin(s.size, s.digest())
		if err != nil {
			t.Fatal(err)
		}
		s.send(t, up, s.size)
		if name, err = up.Commit(context.Background(), s.hashes); err != nil {
			t.Fatal(err)
		}
	})
	if allocated > s.size/8 {
		t.Fatalf("an upload of %d bytes allocated %d", s.size, allocated)
	}
	if name != uploadPrefix+s.id {
		t.Fatalf("named %s, want %s", name, s.id)
	}
	if info, err := os.Stat(filepath.Join(u.dir, s.id)); err != nil || uint64(info.Size()) != s.size {
		t.Fatalf("kept %v, %v", info, err)
	}
	if u.use.disk != 0 || len(u.use.writing) != 0 {
		t.Fatalf("still held: %d bytes, %v", u.use.disk, u.use.writing)
	}
}

// An upload cut short resumes from where it was, and one the Node stopped
// in from its last checkpoint; either way the file is the bytes sent.
func TestAnUploadCutShortResumes(t *testing.T) {
	s := newSynthetic(checkpointEvery + 5<<20 + 99)
	u := newUploads(t, maxUploads)
	up, err := u.begin(s.size, s.digest())
	if err != nil {
		t.Fatal(err)
	}
	s.send(t, up, 3<<20)
	up.Abort(context.Background())

	up, err = u.begin(s.size, s.digest())
	if err != nil || up.Held() != 3<<20 {
		t.Fatalf("resumed from %d: %v", up.Held(), err)
	}
	s.send(t, up, checkpointEvery+2<<20)
	// The Node stops: neither Abort nor Commit, and its store's use is new.
	_ = up.f.Close()
	u.use = &storeUse{inbound: inbound{free: roomy}}

	up, err = u.begin(s.size, s.digest())
	if err != nil || up.Held() != checkpointEvery {
		t.Fatalf("resumed after a stop from %d: %v", up.Held(), err)
	}
	s.send(t, up, s.size)
	name, err := up.Commit(context.Background(), s.hashes)
	if err != nil || name != uploadPrefix+s.id {
		t.Fatalf("named %s, want %s: %v", name, s.id, err)
	}
	if left, _ := os.ReadDir(u.partialDir()); len(left) != 0 {
		t.Fatalf("left partial files %v", left)
	}
}

// An upload the disk has no room for is refused before a byte, with room
// held for those under way counted.
func TestAnUploadTheDiskHasNoRoomForIsRefused(t *testing.T) {
	u := newUploads(t, maxUploads)
	u.use.free = func(string) (uint64, error) { return diskMargin + 8<<20, nil }
	first := newSynthetic(6 << 20)
	up, err := u.begin(first.size, first.digest())
	if err != nil {
		t.Fatal(err)
	}
	second := newSynthetic(3 << 20)
	if _, err := u.begin(second.size, second.digest()); !isCode(err, "full") {
		t.Fatalf("a second upload past the room: %v", err)
	}
	if left, _ := os.ReadDir(u.partialDir()); len(left) != 1 {
		t.Fatalf("a refused upload left %d partial files", len(left)-1)
	}
	up.Abort(context.Background())
	if _, err := u.begin(second.size, second.digest()); err != nil {
		t.Fatalf("once the first let go of its room: %v", err)
	}
	if _, err := u.begin(64<<30+1, [32]byte{}); !isCode(err, "too_large") {
		t.Fatalf("past the protocol's bound: %v", err)
	}
}

func isCode(err error, code string) bool {
	r, ok := err.(*state.Rejection)
	return ok && r.Code == code
}

// A file a message may still name is never let go of for the budget,
// however large, while others are; and copies still find room.
func TestAFileAMessageMayNameIsNotLetGoOf(t *testing.T) {
	u := newUploads(t, 64)
	ctx := context.Background()
	big, err := u.write(ctx, make([]byte, 1000))
	if err != nil {
		t.Fatal(err)
	}
	big = strings.TrimPrefix(big, uploadPrefix)
	old, err := u.write(ctx, []byte("an old file no message names"))
	if err != nil {
		t.Fatal(err)
	}
	old = strings.TrimPrefix(old, uploadPrefix)
	past := time.Now().Add(-uploadHold - time.Minute)
	_ = os.Chtimes(u.pinPath(old), past, past)
	for i := range 3 {
		if _, err := u.write(ctx, []byte(strings.Repeat("x", 40+i))); err != nil {
			t.Fatal(err)
		}
	}
	if u.reserve(60) != nil {
		t.Fatal("a copy found no room past the files held")
	}
	u.release(60)
	if _, err := u.attach("", []*apppb.Attachment{{Blob: uploadPrefix + big, Name: "big.bin"}}); err != nil {
		t.Fatalf("the large file is gone: %v", err)
	}
	if _, err := os.Stat(filepath.Join(u.dir, old)); !os.IsNotExist(err) {
		t.Fatalf("the old file is kept: %v", err)
	}
}

// A file found for a message is not let go of between being found and
// being held as used.
func TestAFileAttachedIsNotLetGoOfAsItIsFound(t *testing.T) {
	u := newUploads(t, 5)
	name, err := u.write(context.Background(), []byte("0123456789"))
	if err != nil {
		t.Fatal(err)
	}
	id := strings.TrimPrefix(name, uploadPrefix)
	past := time.Now().Add(-uploadHold - time.Minute)
	_ = os.Chtimes(u.pinPath(id), past, past)
	var wg sync.WaitGroup
	u.use.attaching = func() {
		wg.Go(func() { u.trim("") })
		time.Sleep(50 * time.Millisecond)
	}
	_, err = u.attach("", []*apppb.Attachment{{Blob: name, Name: "n.txt"}})
	wg.Wait()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(u.dir, id)); err != nil {
		t.Fatalf("a file attached was let go of: %v", err)
	}
}

// A pin long past whose file is gone is swept as an upload begins; the pin
// of a file kept stays.
func TestPinsOfFilesGoneAreSwept(t *testing.T) {
	u := newUploads(t, maxUploads)
	name, err := u.write(context.Background(), []byte("a file kept"))
	if err != nil {
		t.Fatal(err)
	}
	kept := strings.TrimPrefix(name, uploadPrefix)
	gone := strings.Repeat("ab", 32)
	if err := u.pin(gone); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-uploadHold - time.Minute)
	for _, id := range []string{kept, gone} {
		_ = os.Chtimes(u.pinPath(id), past, past)
	}
	if _, err := u.write(context.Background(), []byte("another")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(u.pinPath(gone)); !os.IsNotExist(err) {
		t.Fatalf("the pin of a file gone is left: %v", err)
	}
	if _, err := os.Stat(u.pinPath(kept)); err != nil {
		t.Fatalf("the pin of a file kept is gone: %v", err)
	}
}

// Uploads and copies hold the disk in one ledger: whichever comes first,
// the other is refused what would eat the margin, and given it once the
// first lets go, by an upload cut off or a copy's room released.
func TestUploadsAndCopiesShareTheDisk(t *testing.T) {
	u := newUploads(t, maxUploads)
	u.use.free = func(string) (uint64, error) { return diskMargin + 8<<20, nil }
	upload := newSynthetic(6 << 20)
	up, err := u.begin(upload.size, upload.digest())
	if err != nil {
		t.Fatal(err)
	}
	if err := u.reserve(4 << 20); !isCode(err, "full") {
		t.Fatalf("a copy past an upload's room: %v", err)
	}
	up.Abort(context.Background())
	if err := u.reserve(4 << 20); err != nil {
		t.Fatalf("a copy once the upload was cut off: %v", err)
	}
	other := newSynthetic(5 << 20)
	if _, err := u.begin(other.size, other.digest()); !isCode(err, "full") {
		t.Fatalf("an upload past a copy's room: %v", err)
	}
	u.release(4 << 20)
	up, err = u.begin(other.size, other.digest())
	if err != nil {
		t.Fatalf("an upload once the copy let go of its room: %v", err)
	}
	other.send(t, up, other.size)
	if _, err := up.Commit(context.Background(), other.hashes); err != nil {
		t.Fatal(err)
	}
	if u.use.disk != 0 || u.use.reserved != 0 {
		t.Fatalf("still held: %d bytes of the disk, %d of the budget", u.use.disk, u.use.reserved)
	}
}

// A large file no message may name any longer is let go of to make room
// for an upload the disk lacks it for; while one may, the upload is
// refused.
func TestAnUploadMakesRoomOfFilesNoMessageNames(t *testing.T) {
	u := newUploads(t, maxUploads)
	u.use.free = func(string) (uint64, error) {
		return diskMargin + 8<<20 - uint64(dirBytes(t, u.dir, func(string) bool { return true })), nil
	}
	old, err := u.write(context.Background(), make([]byte, 6<<20))
	if err != nil {
		t.Fatal(err)
	}
	old = strings.TrimPrefix(old, uploadPrefix)
	next := newSynthetic(6 << 20)
	if _, err := u.begin(next.size, next.digest()); !isCode(err, "full") {
		t.Fatalf("an upload past the room of a file pinned: %v", err)
	}
	past := time.Now().Add(-uploadHold - time.Minute)
	_ = os.Chtimes(u.pinPath(old), past, past)
	up, err := u.begin(next.size, next.digest())
	if err != nil {
		t.Fatalf("an upload once the file was no longer pinned: %v", err)
	}
	up.Abort(context.Background())
	if _, err := os.Stat(filepath.Join(u.dir, old)); !os.IsNotExist(err) {
		t.Fatalf("the old file is kept: %v", err)
	}
}

// A partial file whose saved state, or whose last chunks, are not as they
// were kept starts again from nothing, and is kept as the bytes sent.
func TestAPartialFileNotAsKeptStartsAgain(t *testing.T) {
	s := newSynthetic(3<<20 + 5)
	for name, spoil := range map[string]func(u uploads, path string){
		"state": func(_ uploads, path string) {
			b, _ := os.ReadFile(path + ".state")
			b[50] ^= 1
			_ = os.WriteFile(path+".state", b, 0o600)
		},
		"chunk": func(_ uploads, path string) {
			f, _ := os.OpenFile(path, os.O_WRONLY, 0)
			_, _ = f.WriteAt([]byte{'!'}, 2<<20-1)
			_ = f.Close()
		},
	} {
		u := newUploads(t, maxUploads)
		up, err := u.begin(s.size, s.digest())
		if err != nil {
			t.Fatal(err)
		}
		s.send(t, up, 2<<20)
		up.Abort(context.Background())
		spoil(u, up.path)
		if up, err = u.begin(s.size, s.digest()); err != nil || up.Held() != 0 {
			t.Fatalf("%s: resumed from %d: %v", name, up.Held(), err)
		}
		s.send(t, up, s.size)
		if got, err := up.Commit(context.Background(), s.hashes); err != nil || got != uploadPrefix+s.id {
			t.Fatalf("%s: named %s: %v", name, got, err)
		}
	}
}

// Chunks kept before those a resume reads again, that are not the blob's
// though their state is whole, are refused as the upload commits, and the
// next attempt starts again.
func TestChunksKeptThatAreNotTheBlobsAreLetGoOf(t *testing.T) {
	s := newSynthetic(checkpointEvery + 1<<20 + 5)
	u := newUploads(t, maxUploads)
	up, err := u.begin(s.size, s.digest())
	if err != nil {
		t.Fatal(err)
	}
	s.send(t, up, s.size)
	up.hashes[0][0] ^= 1
	up.Abort(context.Background())
	if up, err = u.begin(s.size, s.digest()); err != nil || up.Held() != s.size {
		t.Fatalf("resumed from %d: %v", up.Held(), err)
	}
	if _, err := up.Commit(context.Background(), s.hashes); err == nil {
		t.Fatal("chunks not the blob's were kept")
	}
	if up, err = u.begin(s.size, s.digest()); err != nil || up.Held() != 0 {
		t.Fatalf("then resumed from %d: %v", up.Held(), err)
	}
	up.Abort(context.Background())
}

// A Node that has kept no file yet measures its disk once the store is
// made: a copy shown and an upload sent both find room.
func TestANewStoreTakesFiles(t *testing.T) {
	for name, keep := range map[string]func(u uploads) error{
		"copy": func(u uploads) error {
			_, err := u.keep(context.Background(), strings.NewReader("shown"), 5)
			return err
		},
		"upload": func(u uploads) error {
			_, err := u.write(context.Background(), []byte("sent"))
			return err
		},
	} {
		u := uploads{dir: filepath.Join(t.TempDir(), "uploads"), limit: maxUploads, use: &storeUse{}}
		if err := keep(u); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

// A file reclaim chose to let go of, uploaded again meanwhile, is kept
// once the upload commits, and pinned: its pin is never let go of with
// the copy it was taken for.
func TestAFileUploadedAgainAsItIsReclaimedStaysPinned(t *testing.T) {
	u := newUploads(t, maxUploads)
	s := newSynthetic(2 << 20)
	path := func() string { return filepath.Join(u.dir, s.id) }
	tight := false
	u.use.free = func(string) (uint64, error) {
		if _, err := os.Stat(path()); err == nil && tight {
			return diskMargin + 1<<20, nil
		}
		return diskMargin + 64<<20, nil
	}
	up, err := u.begin(s.size, s.digest())
	if err != nil {
		t.Fatal(err)
	}
	s.send(t, up, s.size)
	if _, err := up.Commit(context.Background(), s.hashes); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-uploadHold - time.Minute)
	_ = os.Chtimes(u.pinPath(s.id), past, past)
	_ = os.Chtimes(path(), past, past)
	// The same bytes again, all written, committing as reclaim chooses.
	again, err := u.begin(s.size, s.digest())
	if err != nil {
		t.Fatal(err)
	}
	s.send(t, again, s.size)
	var wg sync.WaitGroup
	u.use.reclaiming = func() {
		u.use.reclaiming = nil
		wg.Go(func() {
			if _, err := again.Commit(context.Background(), s.hashes); err != nil {
				t.Error(err)
			}
		})
		time.Sleep(50 * time.Millisecond)
	}
	other := newSynthetic(3 << 20)
	tight = true
	if up, err = u.begin(other.size, other.digest()); err != nil {
		t.Fatal(err)
	}
	up.Abort(context.Background())
	wg.Wait()
	if _, err := os.Stat(path()); err != nil {
		t.Fatalf("the file uploaded again is gone: %v", err)
	}
	if !u.pinned(s.id, time.Now()) {
		t.Fatal("the file uploaded again is not pinned")
	}
}
