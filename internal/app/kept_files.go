package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/Bowl42/keywire/go/state"
)

// maxKept is the largest file the store keeps: as many chunks as a blob
// may have, the protocol's bound.
var maxKept = int64(state.MaxBlobChunks) * int64(blobChunk)

// Limits are the State's bounds the App needs past their defaults: blobs
// as large as the protocol carries, for the files agents show.
func Limits() state.Limits { return state.Limits{MaxBlob: uint64(maxKept)} }

// show keeps the file at path for clients to read, returning the blob
// name the upload is kept under and its size: a copy, if it takes no more
// than a quarter of the store's budget; else a reference to the file
// where it is, which must stay there to be read.
func (u uploads) show(ctx context.Context, path string) (string, int64, error) {
	if u.dir == "" {
		return "", 0, errors.New("this Node keeps no files")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return "", 0, err
	}
	if !info.Mode().IsRegular() {
		return "", 0, errors.New("not a file")
	}
	if info.Size() > u.limit/4 {
		id, err := u.refer(ctx, path, f, info)
		return refPrefix + id, info.Size(), err
	}
	id, err := u.keep(ctx, f, info.Size())
	return uploadPrefix + id, info.Size(), err
}

// copying counts the bytes of the copies being made, which the store's
// budget holds room for till they are done.
type copying struct {
	mu    sync.Mutex
	bytes int64
}

func (c *copying) reserve(n, limit int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.bytes+n > limit {
		return false
	}
	c.bytes += n
	return true
}

func (c *copying) release(n int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.bytes -= n
}

func (c *copying) held() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bytes
}

// keep copies in, of size bytes, into the store, a page at a time, under
// the SHA-256 of its bytes, and keeps its blob hash list beside it so a
// read streams it without hashing it again. The copy holds its size of
// the budget while it is made. It returns the file's id.
func (u uploads) keep(ctx context.Context, in io.Reader, size int64) (string, error) {
	if !u.copying.reserve(size, u.limit) {
		return "", &state.Rejection{Code: "busy", Message: "the Node is keeping other files; try again"}
	}
	reserved := true
	release := func() {
		if reserved {
			reserved = false
			u.copying.release(size)
		}
	}
	defer release()
	if err := os.MkdirAll(u.dir, 0o700); err != nil {
		return "", err
	}
	out, err := os.CreateTemp(u.dir, ".new-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(out.Name()) }()
	h := newChunkHasher(blobChunk)
	n, err := copyPaged(ctx, io.MultiWriter(out, h), io.LimitReader(in, size+1))
	if err == nil && n != size {
		err = errors.New("the file changed while it was kept")
	}
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", err
	}
	id, hashes := h.finish()
	if err := os.Rename(out.Name(), filepath.Join(u.dir, id)); err != nil {
		return "", err
	}
	if err := u.keepHashes(id, hashes); err != nil {
		return "", err
	}
	release()
	u.touch(id)
	u.trim(id)
	return id, nil
}

// copyPaged copies src to dst a page at a time until src ends or ctx is
// done.
func copyPaged(ctx context.Context, dst io.Writer, src io.Reader) (int64, error) {
	buf := make([]byte, 64<<10)
	var n int64
	for {
		if err := ctx.Err(); err != nil {
			return n, err
		}
		k, err := src.Read(buf)
		if k > 0 {
			n += int64(k)
			if _, werr := dst.Write(buf[:k]); werr != nil {
				return n, werr
			}
		}
		if errors.Is(err, io.EOF) {
			return n, nil
		}
		if err != nil {
			return n, err
		}
	}
}

// chunkHasher hashes what is written to it whole, and chunk by chunk.
type chunkHasher struct {
	whole, chunk hash.Hash
	size, in     int
	hashes       [][32]byte
}

func newChunkHasher(size int) *chunkHasher {
	return &chunkHasher{whole: sha256.New(), chunk: sha256.New(), size: size}
}

func (c *chunkHasher) Write(p []byte) (int, error) {
	n := len(p)
	c.whole.Write(p)
	for len(p) > 0 {
		k := min(len(p), c.size-c.in)
		c.chunk.Write(p[:k])
		c.in += k
		p = p[k:]
		if c.in == c.size {
			c.hashes = append(c.hashes, [32]byte(c.chunk.Sum(nil)))
			c.chunk.Reset()
			c.in = 0
		}
	}
	return n, nil
}

// finish returns the hex SHA-256 of all written, and the hash list.
func (c *chunkHasher) finish() (string, [][32]byte) {
	if c.in > 0 {
		c.hashes = append(c.hashes, [32]byte(c.chunk.Sum(nil)))
	}
	return hex.EncodeToString(c.whole.Sum(nil)), c.hashes
}

func (u uploads) hashesPath(id string) string { return filepath.Join(u.dir, "hashes", id) }

func (u uploads) keepHashes(id string, hashes [][32]byte) error {
	dir := filepath.Join(u.dir, "hashes")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data := make([]byte, 0, 32*len(hashes))
	for i := range hashes {
		data = append(data, hashes[i][:]...)
	}
	return writeFile(dir, u.hashesPath(id), data)
}

// open opens the kept file id as a blob, streamed from disk. A file kept
// without its hash list, as one a client wrote, is hashed once and its
// list kept.
func (u uploads) open(ctx context.Context, id string) (state.BlobReader, bool, error) {
	f, err := os.Open(filepath.Join(u.dir, id))
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, false, err
	}
	size := uint64(info.Size())
	hashes := u.readHashes(id, blobChunks(size))
	if hashes == nil {
		if _, hashes, err = state.HashBlob(ctx, f, size, blobChunk); err != nil {
			_ = f.Close()
			return nil, false, err
		}
		_ = u.keepHashes(id, hashes)
	}
	u.touch(id)
	return &keptBlob{File: f, size: size, digest: state.BlobDigest(hashes), hashes: hashes}, true, nil
}

// readHashes reads the kept hash list of id, nil unless it has n hashes.
func (u uploads) readHashes(id string, n uint64) [][32]byte {
	data, err := os.ReadFile(u.hashesPath(id))
	if err != nil || uint64(len(data)) != 32*n {
		return nil
	}
	hashes := make([][32]byte, n)
	for i := range hashes {
		hashes[i] = [32]byte(data[32*i:])
	}
	return hashes
}

// blobChunks is how many chunks of blobChunk a blob of size bytes has.
func blobChunks(size uint64) uint64 {
	c := uint64(blobChunk)
	return (size + c - 1) / c
}

type keptBlob struct {
	*os.File
	size   uint64
	digest [32]byte
	hashes [][32]byte
}

func (b *keptBlob) Size() uint64       { return b.size }
func (b *keptBlob) Digest() [32]byte   { return b.digest }
func (b *keptBlob) Hashes() [][32]byte { return b.hashes }
