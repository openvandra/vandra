package app

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"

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
	u := uploads{dir: t.TempDir(), limit: maxUploads}
	ctx := context.Background()

	allocated := allocatedBy(t, func() {
		id, n, err := u.keep(ctx, src)
		if err != nil || n != size {
			t.Fatalf("kept %d bytes: %v", n, err)
		}
		r, ok, err := u.open(ctx, id)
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
