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
	"testing"
	"time"

	"github.com/Bowl42/keywire/go/state"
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
	u := uploads{dir: t.TempDir(), limit: maxUploads, copying: &copying{}}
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

// A file larger than a quarter of the store's budget is not copied: it is
// read from where it is, and only while it is as it was shown.
func TestALargeFileIsReadFromWhereItIsTillItChanges(t *testing.T) {
	ctx := context.Background()
	u := uploads{dir: t.TempDir(), limit: 8 << 20, copying: &copying{}}
	dir := t.TempDir()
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
	if got := readRef(t, u, id); !bytes.Equal(got, data) {
		t.Fatal("the file reads otherwise than it is")
	}

	// Another file of the same size and time behind the same name reads
	// as none: its chunks are not the file's.
	other := filepath.Join(dir, "other.bin")
	if err := os.WriteFile(other, bytes.Repeat([]byte("other "), 3<<20/6), 0o600); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(path)
	_ = os.Chtimes(other, info.ModTime(), info.ModTime())
	_ = os.Remove(link)
	if err := os.Symlink(other, link); err != nil {
		t.Fatal(err)
	}
	r, ok, err := u.openRef(id)
	if err != nil || !ok {
		t.Fatalf("open: %v, %v", ok, err)
	}
	if err := readChunks(r, func([]byte) {}); err == nil {
		t.Fatal("another file read as the one shown")
	}
	_ = r.Close()

	// Changed, or gone, it is refused before any byte.
	later := info.ModTime().Add(time.Second)
	_ = os.Chtimes(other, later, later)
	if _, _, err := u.openRef(id); rejected(err) != "gone" {
		t.Fatalf("changed: %v", err)
	}
	_ = os.Remove(other)
	if _, _, err := u.openRef(id); rejected(err) != "gone" {
		t.Fatalf("gone: %v", err)
	}
}

// Copies being made hold their room in the budget: another that would
// pass it waits for them.
func TestCopiesBeingMadeCountAgainstTheBudget(t *testing.T) {
	ctx := context.Background()
	c := &copying{}
	u := uploads{dir: t.TempDir(), limit: 8 << 20, copying: c}
	path := filepath.Join(t.TempDir(), "file.bin")
	if err := os.WriteFile(path, make([]byte, 2<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	if !c.reserve(7<<20, u.limit) {
		t.Fatal("could not hold room")
	}
	if _, _, err := u.show(ctx, path); rejected(err) != "busy" {
		t.Fatalf("kept past the budget: %v", err)
	}
	c.release(7 << 20)
	if _, _, err := u.show(ctx, path); err != nil {
		t.Fatal(err)
	}
}

func readRef(t *testing.T, u uploads, id string) []byte {
	t.Helper()
	r, ok, err := u.openRef(id)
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
	u := uploads{dir: t.TempDir(), limit: 8 << 20, copying: &copying{}}
	path := filepath.Join(t.TempDir(), "big.bin")
	shown := bytes.Repeat([]byte{'a'}, 3<<20)
	if err := os.WriteFile(path, shown, 0o600); err != nil {
		t.Fatal(err)
	}
	blob, _, err := u.show(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	r, ok, err := u.openRef(strings.TrimPrefix(blob, refPrefix))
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
