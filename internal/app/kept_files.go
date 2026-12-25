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

	"github.com/openvandra/keywire/go/state"
)

// maxKept is the largest file the store keeps: the protocol's bound.
var maxKept = int64(protocolMaxBlob)

// Limits are the State's bounds the App needs past their defaults: blobs
// as large as the protocol carries, for the files agents show; and
// extra slots for remote commands and both legs of forwarded follows.
// Keep headroom while historical follow outcomes age out. Do not lower
// either limit until usage fits both former limits (100000 and 64 MiB).
func Limits() state.Limits {
	return state.Limits{
		MaxBlob:            uint64(maxKept),
		UnlockedCommanding: maxUnlockedCommands,
		Querying:           querySlots() + 2*followSlots() + consensusSlots,
		MaxQueryArgs:       maxConsensusArgs,
		MaxOutcomes:        200_000,
		MaxOutcomeBytes:    128 << 20,
		// Every request is authorized before its admission: a burst of
		// the queries the pools would admit or queue must not be refused
		// forbidden while it waits for the check, nor the requests
		// alongside it.
		Authorizing:    querySlots(),
		AuthorizeQueue: (querySlots()+2*followSlots()+consensusSlots)*(1+queuedPerSlot) + state.DefaultLimits().AuthorizeQueue,
	}
}

// ordinaryQueryArgs bounds every query's args but the consensus group's
// batches, which alone raise the State's bound.
var ordinaryQueryArgs = state.DefaultLimits().MaxQueryArgs

// maxUnlockedCommands bounds the unlocked commands in flight at once.
const maxUnlockedCommands = 128

// show keeps the file at path for clients to read, returning the blob
// name the upload is kept under and its size: a copy, if it takes no more
// than a quarter of the store's budget; else a reference to the file
// where it is, which must stay there, unchanged, to be read: not read
// until it is prepared where the system tells one file from another,
// hashed at once where it does not.
func (u uploads) show(ctx context.Context, path string) (string, int64, error) {
	if u.dir == "" {
		return "", 0, errors.New("this Node keeps no files")
	}
	f, info, err := openRegular(path)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = f.Close() }()
	if info.Size() > u.limit/4 {
		id, err := u.refer(ctx, path, f, info)
		return refPrefix + id, info.Size(), err
	}
	id, err := u.keep(ctx, f, info.Size())
	return uploadPrefix + id, info.Size(), err
}

// keep copies in, of size bytes, into the store, a page at a time, under
// the SHA-256 of its bytes, and keeps its blob hash list beside it so a
// read streams it without hashing it again. The copy holds its size of
// the budget while it is made, room made for it first. It returns the
// file's id.
func (u uploads) keep(ctx context.Context, in io.Reader, size int64) (string, error) {
	if err := u.reserve(size); err != nil {
		return "", err
	}
	reserved := true
	release := func() {
		if reserved {
			reserved = false
			u.release(size)
		}
	}
	// The room is held while the copy is on disk: let go of only once it
	// is named, or removed.
	tmp := ""
	defer func() {
		if tmp != "" {
			if err := os.Remove(tmp); err != nil && !errors.Is(err, os.ErrNotExist) {
				return
			}
		}
		release()
	}()
	if err := os.MkdirAll(u.dir, 0o700); err != nil {
		return "", err
	}
	out, err := os.CreateTemp(u.dir, ".new-")
	if err != nil {
		return "", err
	}
	tmp = out.Name()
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
	if err := u.publish(tmp, id, hashes); err != nil {
		return "", err
	}
	tmp = ""
	release()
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
	return writeHashes(u.hashesPath(id), hashes)
}

// writeHashes writes a hash list to path.
func writeHashes(path string, hashes [][32]byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return writeFile(dir, path, hashBytes(hashes))
}

func hashBytes(hashes [][32]byte) []byte {
	data := make([]byte, 0, 32*len(hashes))
	for i := range hashes {
		data = append(data, hashes[i][:]...)
	}
	return data
}

// open opens the kept file id as a blob, streamed from disk. A file kept
// without its hash list, as one a client wrote, is hashed once and its
// list kept.
func (u uploads) open(ctx context.Context, id string) (state.BlobReader, bool, error) {
	f, done, err := u.openReading(id)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if u.use.opened != nil {
		u.use.opened()
	}
	fail := func(err error) (state.BlobReader, bool, error) {
		_ = f.Close()
		done()
		return nil, false, err
	}
	info, err := f.Stat()
	if err != nil {
		return fail(err)
	}
	size := uint64(info.Size())
	hashes := u.readHashes(id, blobChunks(size))
	if hashes == nil {
		if _, hashes, err = state.HashBlob(ctx, f, size, blobChunk); err != nil {
			return fail(err)
		}
		_ = u.keepHashes(id, hashes)
	}
	u.touch(id)
	b := newVerifiedBlob(f, size, state.BlobDigest(hashes), hashes)
	b.done = done
	return b, true, nil
}

// readHashes reads the kept hash list of id, nil unless it has n hashes.
func (u uploads) readHashes(id string, n uint64) [][32]byte {
	return readHashesAt(u.hashesPath(id), n)
}

// readHashesAt reads the hash list at path, nil unless it has n hashes.
func readHashesAt(path string, n uint64) [][32]byte {
	data, err := os.ReadFile(path)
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
