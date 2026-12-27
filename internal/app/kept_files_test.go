package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/keywire/go/state"
)

// readChunks reads r chunk by chunk, as the State does, checking each
// against its hash and its hash list against the digest.
func readChunks(r state.BlobReader, each func([]byte)) error {
	hashes := r.Hashes()
	if uint64(len(hashes)) != blobChunks(r.Size()) || state.BlobDigest(hashes) != r.Digest() {
		return errors.New("the hash list is not the blob's")
	}
	buf := make([]byte, blobChunk)
	for i, off := 0, uint64(0); off < r.Size(); i, off = i+1, off+uint64(blobChunk) {
		n := int(min(uint64(blobChunk), r.Size()-off))
		if _, err := r.ReadAt(buf[:n], int64(off)); err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		if sha256.Sum256(buf[:n]) != hashes[i] {
			return errors.New("a chunk is not its hash's")
		}
		each(buf[:n])
	}
	return nil
}

// A file shown far larger than the old bound is kept and read back a page
// and a chunk at a time, never held whole.
func TestALargeFileStreamsWithoutBeingHeldWhole(t *testing.T) {
	const size = 96<<20 + 12345
	src := filepath.Join(t.TempDir(), "big.bin")
	f, err := os.Create(src)
	if err != nil {
		t.Fatal(err)
	}
	page := make([]byte, 1<<20)
	whole := sha256.New()
	for left := size; left > 0; {
		n := min(left, len(page))
		for i := range n {
			page[i] = byte(left - i)
		}
		_, _ = f.Write(page[:n])
		whole.Write(page[:n])
		left -= n
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	u := uploads{dir: t.TempDir(), limit: maxUploads, use: &storeUse{}}
	ctx := context.Background()

	allocated := allocatedBy(t, func() {
		blob, n, err := u.show(ctx, src)
		if err != nil || n != size || !strings.HasPrefix(blob, uploadPrefix) {
			t.Fatalf("kept %d bytes as %s: %v", n, blob, err)
		}
		r, ok, err := u.open(ctx, strings.TrimPrefix(blob, uploadPrefix))
		if err != nil || !ok || r.Size() != size {
			t.Fatalf("open: %v, %v", ok, err)
		}
		defer func() { _ = r.Close() }()
		read := sha256.New()
		if err := readChunks(r, func(chunk []byte) { read.Write(chunk) }); err != nil {
			t.Fatal(err)
		}
		if string(read.Sum(nil)) != string(whole.Sum(nil)) {
			t.Fatal("the bytes read are not the file's")
		}
	})
	if allocated > size/8 {
		t.Fatalf("keeping and reading %d bytes allocated %d", size, allocated)
	}
}

func allocatedBy(t *testing.T, f func()) uint64 {
	t.Helper()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// show keeps the file at path as showing it does.
func (u uploads) show(ctx context.Context, path string) (string, int64, error) {
	_, f, info, err := u.app.openReadable(ctx, path)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = f.Close() }()
	return u.keepShown(ctx, path, f, info)
}

// A file larger than a quarter of the store's budget is not copied, nor
// read when shown: it is read from where it is once prepared, and only
// while it is as it was shown.
func TestALargeFileIsReadFromWhereItIsOnlyOncePrepared(t *testing.T) {
	ctx := context.Background()
	u := uploads{dir: t.TempDir(), limit: 8 << 20, use: &storeUse{}}
	dir := t.TempDir()

	t.Run("not read when shown", func(t *testing.T) {
		// Sparse, 60 GiB: hashing it would take far longer than showing it
		// may.
		huge := filepath.Join(t.TempDir(), "huge.bin")
		f, err := os.Create(huge)
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(f.Truncate(60<<30), f.Close()); err != nil {
			t.Skipf("no file of 60 GiB here: %v", err)
		}
		began := time.Now()
		blob, _, err := u.show(ctx, huge)
		id, ok := strings.CutPrefix(blob, refPrefix)
		if err != nil || !ok || time.Since(began) > 3*time.Second {
			t.Fatalf("shown as %q in %v: %v", blob, time.Since(began), err)
		}
		if _, _, err := u.openRef(t.Context(), id); rejected(err) != "unprepared" {
			t.Fatalf("read before it was prepared: %v", err)
		}
	})

	data := bytes.Repeat([]byte("shown "), 3<<20/6)
	path := filepath.Join(dir, "big.bin")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.bin")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	blob, _, err := u.show(ctx, link)
	id, ok := strings.CutPrefix(blob, refPrefix)
	if err != nil || !ok {
		t.Fatalf("shown as %q: %v", blob, err)
	}
	if entries, _ := os.ReadDir(u.dir); slices.ContainsFunc(entries, func(e os.DirEntry) bool { return validUpload(e.Name()) }) {
		t.Fatal("the file was copied")
	}
	if err := u.prepareRef(ctx, id, func(uint64) {}); err != nil {
		t.Fatal(err)
	}
	if got := readRef(t, u, id); !bytes.Equal(got, data) {
		t.Fatal("the file reads otherwise than it is")
	}

	// Another file of the same size and time put behind the name since it
	// was shown is not hashed as the one shown, nor read.
	other := filepath.Join(dir, "other.bin")
	if err := os.WriteFile(other, bytes.Repeat([]byte("other "), 3<<20/6), 0o600); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(path)
	_ = os.Chtimes(other, info.ModTime(), info.ModTime())
	swapped := filepath.Join(dir, "swapped.bin")
	if err := os.Symlink(path, swapped); err != nil {
		t.Fatal(err)
	}
	blob, _, _ = u.show(ctx, swapped)
	swappedID := strings.TrimPrefix(blob, refPrefix)
	_ = os.Remove(swapped)
	if err := os.Symlink(other, swapped); err != nil {
		t.Fatal(err)
	}
	if err := u.prepareRef(ctx, swappedID, func(uint64) { t.Fatal("another file was read") }); rejected(err) != "gone" {
		t.Fatalf("prepared another file: %v", err)
	}
	_ = os.Remove(link)
	if err := os.Symlink(other, link); err != nil {
		t.Fatal(err)
	}
	if _, _, err := u.openRef(t.Context(), id); rejected(err) != "gone" {
		t.Fatalf("swapped: %v", err)
	}
	_ = os.Remove(other)
	if _, _, err := u.openRef(t.Context(), id); rejected(err) != "gone" {
		t.Fatalf("gone: %v", err)
	}
}

// A file shown by reference that is changed before it is prepared, in
// place or by another put in its place, its size and time of change put
// back, is refused as changed, not hashed and sent as the one shown.
func TestAFileChangedBeforeItIsPreparedIsRefused(t *testing.T) {
	ctx := context.Background()
	u := uploads{dir: t.TempDir(), limit: 8 << 20, use: &storeUse{}}
	dir := t.TempDir()
	shown := bytes.Repeat([]byte{'a'}, 3<<20)
	changes := map[string]func(path string) error{
		"in place": func(path string) error {
			f, err := os.OpenFile(path, os.O_WRONLY, 0)
			if err != nil {
				return err
			}
			_, err = f.WriteAt([]byte{'b'}, 1<<20)
			return errors.Join(err, f.Close())
		},
		"replaced": func(path string) error {
			other := path + ".new"
			if err := os.WriteFile(other, bytes.Repeat([]byte{'b'}, len(shown)), 0o600); err != nil {
				return err
			}
			return os.Rename(other, path)
		},
	}
	for name, change := range changes {
		path := filepath.Join(dir, strings.ReplaceAll(name, " ", "-")+".bin")
		if err := os.WriteFile(path, shown, 0o600); err != nil {
			t.Fatal(err)
		}
		info, _ := os.Stat(path)
		blob, _, err := u.show(ctx, path)
		id, ok := strings.CutPrefix(blob, refPrefix)
		if err != nil || !ok {
			t.Fatalf("%s: shown as %q: %v", name, blob, err)
		}
		if u.prepared(id, uint64(len(shown))) {
			// Hashed as it was shown, where the system tells no file apart:
			// its chunks' hashes refuse it.
			continue
		}
		// Coarse clocks tick between the file's writing and its change.
		time.Sleep(20 * time.Millisecond)
		if err := change(path); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(path, info.ModTime(), info.ModTime())
		if after, _ := os.Stat(path); after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
			t.Fatalf("%s: size and time not put back", name)
		}
		if err := u.prepareRef(ctx, id, func(uint64) {}); rejected(err) != "gone" {
			t.Fatalf("%s: prepared: %v", name, err)
		}
		if _, _, err := u.openRef(t.Context(), id); rejected(err) != "gone" {
			t.Fatalf("%s: read: %v", name, err)
		}
	}
}

// Copies being made hold their room in the budget, made for them first
// out of the files kept, least recently used first but never one being
// read: what is kept and what is being written never pass the budget.
func TestCopiesMakeRoomWithinTheBudget(t *testing.T) {
	ctx := context.Background()
	u := uploads{dir: t.TempDir(), limit: 8 << 20, use: &storeUse{}}
	var ids []string
	for i := range 7 {
		id, err := u.keep(ctx, bytes.NewReader(bytes.Repeat([]byte{byte('a' + i)}, 1<<20)), 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(time.Duration(i-10) * time.Minute)
		_ = os.Chtimes(filepath.Join(u.dir, id), at, at)
		ids = append(ids, id)
	}
	read, ok, err := u.open(ctx, ids[0])
	if err != nil || !ok {
		t.Fatalf("open: %v, %v", ok, err)
	}

	// Three copies of 2 MiB each, stopped halfway.
	gate := make(chan struct{})
	results := make(chan error, 3)
	for i := range 3 {
		r, w := io.Pipe()
		go func() {
			_, _ = w.Write(bytes.Repeat([]byte{byte('p' + i)}, 1<<20))
			<-gate
			_, _ = w.Write(bytes.Repeat([]byte{byte('p' + i)}, 1<<20))
			_ = w.Close()
		}()
		go func() {
			_, err := u.keep(ctx, r, 2<<20)
			results <- err
		}()
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		u.use.mu.Lock()
		reserved := u.use.reserved
		u.use.mu.Unlock()
		if reserved == 6<<20 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("held %d bytes", reserved)
		}
		time.Sleep(time.Millisecond)
	}
	if on := onDisk(t, u.dir); on > u.limit {
		t.Fatalf("%d bytes on disk, past the budget", on)
	}
	if kept := keptBytes(t, u.dir); kept+6<<20 > u.limit {
		t.Fatalf("%d bytes kept besides the room held", kept)
	}
	if _, err := os.Stat(filepath.Join(u.dir, ids[0])); err != nil {
		t.Fatal("a file being read was let go of")
	}
	// No room is left but the one read's: another copy waits for it.
	extra := bytes.Repeat([]byte{'z'}, 2<<20)
	if _, err := u.keep(ctx, bytes.NewReader(extra), 2<<20); rejected(err) != "busy" {
		t.Fatalf("kept past the budget: %v", err)
	}
	_ = read.Close()
	if _, err := u.keep(ctx, bytes.NewReader(extra), 2<<20); err != nil {
		t.Fatal(err)
	}
	close(gate)
	for range 3 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if kept := keptBytes(t, u.dir); kept > u.limit {
		t.Fatalf("%d bytes kept", kept)
	}
}

// keptBytes are the bytes of the files kept in dir; onDisk, those and
// the copies being written.
func keptBytes(t *testing.T, dir string) int64 { return dirBytes(t, dir, validUpload) }

func onDisk(t *testing.T, dir string) int64 {
	return dirBytes(t, dir, func(name string) bool { return validUpload(name) || strings.HasPrefix(name, ".new-") })
}

func dirBytes(t *testing.T, dir string, counted func(string) bool) int64 {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var n int64
	for _, e := range entries {
		if info, err := e.Info(); err == nil && counted(e.Name()) {
			n += info.Size()
		}
	}
	return n
}

func readRef(t *testing.T, u uploads, id string) []byte {
	t.Helper()
	r, ok, err := u.openRef(t.Context(), id)
	if err != nil || !ok {
		t.Fatalf("open: %v, %v", ok, err)
	}
	defer func() { _ = r.Close() }()
	var out bytes.Buffer
	if err := readChunks(r, func(c []byte) { out.Write(c) }); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// A file changed on disk while it is read gives out none of its changed
// bytes, not even those of a chunk's first page: the reader the State
// reads from checks each whole chunk before any of it is read.
func TestNoByteOfAFileChangedWhileReadIsGivenOut(t *testing.T) {
	ctx := context.Background()
	u := uploads{dir: t.TempDir(), limit: 8 << 20, use: &storeUse{}}
	path := filepath.Join(t.TempDir(), "big.bin")
	shown := bytes.Repeat([]byte{'a'}, 3<<20)
	if err := os.WriteFile(path, shown, 0o600); err != nil {
		t.Fatal(err)
	}
	blob, _, err := u.show(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := u.prepareRef(ctx, strings.TrimPrefix(blob, refPrefix), func(uint64) {}); err != nil {
		t.Fatal(err)
	}
	r, ok, err := u.openRef(t.Context(), strings.TrimPrefix(blob, refPrefix))
	if err != nil || !ok {
		t.Fatalf("open: %v, %v", ok, err)
	}
	defer func() { _ = r.Close() }()
	page := make([]byte, 256<<10)
	for off := int64(0); off < int64(blobChunk); off += int64(len(page)) {
		if n, err := r.ReadAt(page, off); n != len(page) || err != nil {
			t.Fatalf("chunk 0 at %d: %d, %v", off, n, err)
		}
	}
	// The second chunk changes in place, on the file the reader holds.
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(bytes.Repeat([]byte{'b'}, blobChunk), int64(blobChunk)); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	for i := range page {
		page[i] = 0
	}
	n, err := r.ReadAt(page, int64(blobChunk))
	if n != 0 || rejected(err) != "gone" || bytes.IndexByte(page, 'b') >= 0 {
		t.Fatalf("the changed chunk gave out %d bytes: %v", n, err)
	}
}

// A file is not let go of once it is opened to be read, not even while
// its hash list is still being made: its space and its name stay
// counted, for the read to be taken up again.
func TestAFileOpenedToBeReadIsNotLetGoOf(t *testing.T) {
	ctx := context.Background()
	u := uploads{dir: t.TempDir(), limit: 4 << 20, use: &storeUse{}}
	id, err := u.keep(ctx, bytes.NewReader(bytes.Repeat([]byte{'k'}, 2<<20)), 2<<20)
	if err != nil {
		t.Fatal(err)
	}
	// As a file a client wrote, it has no hash list yet.
	_ = os.Remove(u.hashesPath(id))
	u.use.opened = func() {
		// Another copy wants all the room meanwhile.
		if u.reserve(4<<20) == nil {
			u.release(4 << 20)
		}
	}
	r, ok, err := u.open(ctx, id)
	if err != nil || !ok {
		t.Fatalf("open: %v, %v", ok, err)
	}
	defer func() { _ = r.Close() }()
	if _, err := os.Stat(filepath.Join(u.dir, id)); err != nil {
		t.Fatalf("let go of while being read: %v", err)
	}
}

// The same bytes kept again while a read holds them are the file read,
// not another put in its place, which the store would no longer count.
func TestTheSameBytesKeptAgainAreTheFileRead(t *testing.T) {
	ctx := context.Background()
	u := uploads{dir: t.TempDir(), limit: 4 << 20, use: &storeUse{}}
	data := bytes.Repeat([]byte{'s'}, 1<<20)
	id, err := u.keep(ctx, bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	r, ok, err := u.open(ctx, id)
	if err != nil || !ok {
		t.Fatalf("open: %v, %v", ok, err)
	}
	defer func() { _ = r.Close() }()
	held, err := r.(*verifiedBlob).f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		again, err := u.keep(ctx, bytes.NewReader(data), int64(len(data)))
		if err != nil || again != id {
			t.Fatalf("kept again as %s: %v", again, err)
		}
	}
	named, err := os.Stat(filepath.Join(u.dir, id))
	if err != nil || !os.SameFile(held, named) {
		t.Fatalf("the file read was replaced: %v", err)
	}
	if on := onDisk(t, u.dir); on != int64(len(data)) {
		t.Fatalf("%d bytes on disk", on)
	}
}

// A copy of bytes the store has already is gone from disk before its
// room is let go of, so no other copy is written into room it takes.
func TestACopyOfBytesKeptAlreadyIsGoneBeforeItsRoom(t *testing.T) {
	ctx := context.Background()
	u := uploads{dir: t.TempDir(), limit: 2 << 20, use: &storeUse{}}
	data := bytes.Repeat([]byte{'d'}, 1<<20)
	if _, err := u.keep(ctx, bytes.NewReader(data), 1<<20); err != nil {
		t.Fatal(err)
	}
	var on int64
	held := false
	u.use.released = func() {
		u.use.released = nil
		// Another copy asks for room as soon as this one lets go of it.
		if held = u.reserve(1<<20) == nil; held {
			on = onDisk(t, u.dir)
		}
	}
	if _, err := u.keep(ctx, bytes.NewReader(data), 1<<20); err != nil {
		t.Fatal(err)
	}
	if held && on+1<<20 > u.limit {
		t.Fatalf("room let go of with %d bytes on disk: the other copy passes the budget", on)
	}
}

// Where the system tells no file from another, a file shown is hashed as
// it is shown, so other bytes of the same size and time of change shown
// again from the same path are read as themselves, not refused as the
// first file changed.
func TestOtherBytesShownAgainWithoutStampsReadAsThemselves(t *testing.T) {
	defer func(was func(*os.File, os.FileInfo) (fileID, bool)) { stampFile = was }(stampFile)
	stampFile = func(*os.File, os.FileInfo) (fileID, bool) { return fileID{}, false }
	ctx := context.Background()
	u := uploads{dir: t.TempDir(), limit: 8 << 20, use: &storeUse{}}
	path := filepath.Join(t.TempDir(), "big.bin")
	first, second := bytes.Repeat([]byte{'a'}, 3<<20), bytes.Repeat([]byte{'b'}, 3<<20)
	if err := os.WriteFile(path, first, 0o600); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(path)
	blobA, _, err := u.show(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, second, 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(path, info.ModTime(), info.ModTime())
	blobB, _, err := u.show(ctx, path)
	if err != nil || blobB == blobA {
		t.Fatalf("shown again as %q: %v", blobB, err)
	}
	if got := readRef(t, u, strings.TrimPrefix(blobB, refPrefix)); !bytes.Equal(got, second) {
		t.Fatal("the bytes shown again read otherwise")
	}
	// The first file's chunks' hashes refuse the second's bytes.
	if r, ok, err := u.openRef(t.Context(), strings.TrimPrefix(blobA, refPrefix)); err == nil && ok {
		err = readChunks(r, func([]byte) {})
		_ = r.Close()
		if err == nil {
			t.Fatal("the first file read from the second's bytes")
		}
	}
}

// A reference's hash list is written only as the disk ledger uploads use
// lets it: on a disk with no room past the margin, preparing is refused
// as full, and nothing is written.
func TestPreparingAReferenceHoldsItsDiskInTheLedger(t *testing.T) {
	ctx := context.Background()
	var avail atomic.Uint64
	u := uploads{dir: t.TempDir(), limit: 8 << 20, use: &storeUse{}}
	u.use.free = func(string) (uint64, error) { return avail.Load(), nil }
	avail.Store(diskMargin + 1<<30)
	path := filepath.Join(t.TempDir(), "big.bin")
	if err := os.WriteFile(path, bytes.Repeat([]byte{'r'}, 3<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	blob, _, err := u.show(ctx, path)
	id, ok := strings.CutPrefix(blob, refPrefix)
	if err != nil || !ok || u.prepared(id, 3<<20) {
		t.Skipf("shown as %q, hashed already where the system tells no file apart: %v", blob, err)
	}
	avail.Store(diskMargin + 32)
	if err := u.prepareRef(ctx, id, func(uint64) {}); rejected(err) != "full" {
		t.Fatalf("prepared past the disk's margin: %v", err)
	}
	if u.prepared(id, 3<<20) || u.use.disk != 0 {
		t.Fatalf("written past the margin, or its room still held: %d", u.use.disk)
	}
	avail.Store(diskMargin + 1<<30)
	if err := u.prepareRef(ctx, id, func(uint64) {}); err != nil || !u.prepared(id, 3<<20) || u.use.disk != 0 {
		t.Fatalf("prepared: %v, its room still held: %d", err, u.use.disk)
	}
}

// Making room for uploads lets go of uploads only: a file shown by
// reference, and its hash list, stay through the budget's eviction, the
// disk's reclaim and the sweep of pins.
func TestMakingRoomForUploadsLeavesReferences(t *testing.T) {
	ctx := context.Background()
	u := uploads{dir: t.TempDir(), limit: 8 << 20, use: &storeUse{}}
	avail := uint64(diskMargin + 1<<30)
	u.use.free = func(string) (uint64, error) { return avail, nil }
	path := filepath.Join(t.TempDir(), "big.bin")
	shown := bytes.Repeat([]byte{'r'}, 3<<20)
	if err := os.WriteFile(path, shown, 0o600); err != nil {
		t.Fatal(err)
	}
	blob, _, err := u.show(ctx, path)
	id, ok := strings.CutPrefix(blob, refPrefix)
	if err != nil || !ok {
		t.Fatalf("shown as %q: %v", blob, err)
	}
	if err := u.prepareRef(ctx, id, func(uint64) {}); err != nil {
		t.Fatal(err)
	}
	// Copies past the budget, then a disk too full for more.
	for i := range 6 {
		if _, err := u.keep(ctx, bytes.NewReader(bytes.Repeat([]byte{byte('a' + i)}, 2<<20)), 2<<20); err != nil {
			t.Fatal(err)
		}
	}
	avail = diskMargin
	u.use.mu.Lock()
	_ = u.admit(1 << 20)
	u.sweep(time.Now().Add(365 * 24 * time.Hour))
	u.use.mu.Unlock()
	if got := readRef(t, u, id); !bytes.Equal(got, shown) {
		t.Fatal("the file shown reads otherwise")
	}
}

// Where the system tells no file apart, a reference is named by its
// bytes' digest, the hash of its hash list: an upload of those hashes
// shares its name, yet not its hash list; and other bytes put in the
// file's place are never hashed as it, nor sent.
func TestAnUploadNamedAsAReferenceLeavesItsHashes(t *testing.T) {
	defer func(was func(*os.File, os.FileInfo) (fileID, bool)) { stampFile = was }(stampFile)
	stampFile = func(*os.File, os.FileInfo) (fileID, bool) { return fileID{}, false }
	ctx := context.Background()
	u := uploads{dir: t.TempDir(), limit: 8 << 20, use: &storeUse{}}
	path := filepath.Join(t.TempDir(), "big.bin")
	a, b := bytes.Repeat([]byte{'a'}, 3<<20), bytes.Repeat([]byte{'b'}, 3<<20)
	if err := os.WriteFile(path, a, 0o600); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(path)
	blob, _, err := u.show(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	id := strings.TrimPrefix(blob, refPrefix)
	_, hashes, _ := state.HashBlob(ctx, bytes.NewReader(a), uint64(len(a)), blobChunk)
	upload, err := u.keep(ctx, bytes.NewReader(hashBytes(hashes)), int64(32*len(hashes)))
	if err != nil || upload != id {
		t.Fatalf("the upload of the hashes is named %q, not %q: %v", upload, id, err)
	}
	// The file shown is still prepared, and read as it is.
	if got := readRef(t, u, id); !bytes.Equal(got, a) {
		t.Fatal("the file shown reads otherwise")
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(path, info.ModTime(), info.ModTime())
	sent := func() bool {
		r, ok, err := u.openRef(t.Context(), id)
		if err != nil || !ok {
			return false
		}
		defer func() { _ = r.Close() }()
		return readChunks(r, func([]byte) {}) == nil
	}
	if sent() {
		t.Fatal("the other bytes are sent as the file shown")
	}
	// Its hash list lost, it is prepared again: not as the other bytes.
	_ = os.Remove(u.refHashesPath(id))
	if err := u.prepareRef(ctx, id, func(uint64) {}); rejected(err) != "gone" {
		t.Fatalf("prepared the other bytes: %v", err)
	}
	if sent() {
		t.Fatal("the other bytes are sent as the file shown")
	}
}

// A reference let go of while it is being prepared keeps no hash list:
// its preparing fails as gone. And hash lists left of references gone,
// or cut short in their writing, are swept.
func TestAReferenceLetGoOfWhilePreparedLeavesNoHashes(t *testing.T) {
	defer func(n int) { maxRefs = n }(maxRefs)
	maxRefs = 1
	ctx := context.Background()
	u := uploads{dir: t.TempDir(), limit: 8 << 20, use: &storeUse{}}
	dir := t.TempDir()
	show := func(name string, b byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, bytes.Repeat([]byte{b}, 3<<20), 0o600); err != nil {
			t.Fatal(err)
		}
		blob, _, err := u.show(ctx, path)
		id, ok := strings.CutPrefix(blob, refPrefix)
		if err != nil || !ok {
			t.Fatalf("shown as %q: %v", blob, err)
		}
		return id
	}
	first := show("first.bin", 'f')
	if u.prepared(first, 3<<20) {
		t.Skip("hashed as it is shown, where the system tells no file apart")
	}
	var second string
	err := u.prepareRef(ctx, first, func(uint64) {
		if second == "" {
			// Another shown meanwhile, past the bound: the first goes.
			second = show("second.bin", 's')
		}
	})
	if rejected(err) != "gone" {
		t.Fatalf("prepared a reference let go of: %v", err)
	}
	if _, err := os.Stat(u.refHashesPath(first)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("its hash list is kept: %v", err)
	}

	// Lists left of a reference gone, and of a write cut short, long ago.
	_ = u.prepareRef(ctx, second, func(uint64) {})
	hashes := filepath.Dir(u.refHashesPath(second))
	orphan, partial := filepath.Join(hashes, first), filepath.Join(hashes, ".new-123")
	for _, p := range []string{orphan, partial} {
		if err := os.WriteFile(p, make([]byte, 32), 0o600); err != nil {
			t.Fatal(err)
		}
		long := time.Now().Add(-2 * uploadHold)
		_ = os.Chtimes(p, long, long)
	}
	u.use.mu.Lock()
	u.sweep(time.Now())
	u.use.mu.Unlock()
	for _, p := range []string{orphan, partial} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s is kept", filepath.Base(p))
		}
	}
	if !u.prepared(second, 3<<20) {
		t.Fatal("a reference's own hash list was swept")
	}
}
